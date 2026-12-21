"""Bridge between the Mini PC's own web app and wids-backend, over SSH.

Use it until `backend_client.py` is installed on the Mini PC. Nothing is
installed there: every step is a `curl` to the app's own API on 127.0.0.1:5000.

Every 15 s it reads /api/monitor/status and sends health, model status, the
per-second traffic counters and the alerts. Every hour it sends the training
info (slow to compute on the Mini PC).

With --allow-capture it also runs packet captures that an admin starts in the
web UI. The sensor has one adapter, so for each capture the bridge pauses the
live monitor, records, and starts the monitor again. A timer left on the Mini PC
starts the monitor even if this computer is switched off half-way.

Any MAC address that is not an access point is masked in text and replaced by an
HMAC code in uploaded packets. The original files stay on the Mini PC.

    python tools/minipc_bridge.py --ssh user@host --key-file device.key \
        --ca-file deploy/caddy-root.crt --allow-capture
"""
import argparse
import datetime
import json
import math
import os
import re
import secrets
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request

EDGE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "wids-edge", "mo_app")
sys.path.append(os.environ.get("WIDS_EDGE_DIR", EDGE))
from backend_client import normalise_alert, pseudonymise_chunk  # noqa: E402  (same code the sensor will use)

MAX_UPLOAD = 64 * 1024 * 1024   # server limit
JOB_EVERY = 3.0
WATCHDOG_MARGIN = 180           # s after the time limit before the Mini PC restarts the monitor by itself
SERIES = ("frames", "mgmt", "ctrl", "data", "deauth")
RETRAIN_EVERY = 3600        # mo_app/monitor.py; only used to derive the last refit time
MAC = re.compile(r"\b(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}\b", re.I)


def num(v):
    return float(v) if isinstance(v, (int, float)) and not isinstance(v, bool) and math.isfinite(v) else None


def integer(v):
    v = num(v)
    return None if v is None else int(v)


def clean(d):
    """Drop None values: every optional field may simply be absent."""
    return {k: v for k, v in d.items() if v is not None}


def mask(text, known, limit=500):
    if text is None:
        return None
    return MAC.sub(lambda m: m.group(0) if m.group(0).lower().replace("-", ":") in known else "[mac]",
                   str(text))[:limit]


def known_bssids(st):
    return {a["bssid"].lower() for k in ("aps", "pending_aps") for a in st.get(k) or [] if a.get("bssid")}


def to_brain(b, now):
    nxt = integer(b.get("next_retrain_in"))
    # The page's "last_retrain" is only recorded when the data grew by 10 %, so the
    # real refit time is derived from the countdown. 0 = due now / unknown.
    last_fit = now - (RETRAIN_EVERY - nxt) if nxt else None
    return clean({
        "power": num(b.get("power")) or 0.0, "level": str(b.get("level") or ""),
        "a_trusted": bool(b.get("a_trusted")),
        **{k: num(b.get(k)) for k in ("coverage", "stability", "fa_score", "fa_events_per_hour", "hours_of_data")},
        "fa_hours_measured": integer(b.get("fa_hours_measured")),
        "coverage_grid": b.get("coverage_grid"), "train_windows": integer(b.get("train_windows")),
        "last_fit": last_fit, "next_retrain_in": nxt, "protected_ssids": b.get("protected_ssids") or [],
        "a_distrust_since": integer(b.get("a_distrust_since")), "train_policy": b.get("train_policy"),
        "learning_paused": bool(b.get("learning_paused")),
    })


def to_detector(d):
    return clean({
        "a_threshold": num(d.get("a_threshold")) or 0.0, "a_threshold_source": d.get("a_threshold_source"),
        "single_occurrence": [{"feature": r["feature"], "meaning": r["meaning"]}
                              for r in d.get("single_occurrence") or []],
        "flood_limits": [clean({"feature": r["feature"], "meaning": r["meaning"], "limit": num(r.get("limit"))})
                         for r in d.get("flood_limits") or []],
    })


def to_shadow(st, known):
    out = []
    g = st.get("lightgbm")
    if g:
        err, run = g.get("last_error_at") or 0, g.get("last_run") or 0
        state = ("not_configured" if not g.get("installed") else "failing" if err > run
                 else "running" if run else "waiting")
        out.append(clean({
            "key": "lightgbm", "state": state, "model": g.get("model"), "revision": g.get("revision"),
            "last_run": integer(g.get("last_run")), "last_error": mask(g.get("last_error"), known),
            "last_error_at": integer(g.get("last_error_at")), "windows_24h": integer(g.get("windows_24h")),
            "non_normal_share_24h": num(g.get("non_normal_share_24h")),
            "by_class_24h": {k: int(v) for k, v in (g.get("by_class_24h") or {}).items()},
            "stats": clean({k: num(g.get(k)) for k in ("chunks_done", "chunks_failed", "chunks_skipped",
                                                       "chunks_24h", "queue", "mean_run_s")}),
        }))
    c = st.get("model_c")
    if c:
        state = ("not_configured" if not c.get("configured") else "running" if c.get("healthy")
                 else "failing" if c.get("last_error") else "waiting")
        out.append(clean({
            "key": "model_c", "state": state, "model": c.get("model"), "last_run": integer(c.get("last_ok")),
            "last_error": mask(c.get("last_error"), known), "last_error_at": integer(c.get("last_error_at")),
            "by_class_24h": {k: int(v) for k, v in (c.get("shadow_alerts_24h") or {}).items()},
            "stats": clean({k: num(c.get(k)) for k in ("calls_ok", "calls_failed", "dropped", "latency_ms")}),
        }))
    return out


def to_status(st, now):
    known = known_bssids(st)
    return clean({
        "sent_at": now,
        "brain": to_brain(st["brain"], now) if st.get("brain") else None,
        "detector": to_detector(st["detector"]) if st.get("detector") else None,
        "shadow_models": to_shadow(st, known),
        "pending_aps": [clean({
            "bssid": p["bssid"].lower(), "ssids": p.get("ssids") or [], "first_seen": int(p["first_seen"]),
            "last_seen": int(p["last_seen"]), "seconds": int(p.get("seconds") or 0),
            "signal": num(p.get("signal")), "local_admin": bool(p.get("local_admin")),
        }) for p in (st.get("pending_aps") or [])[:500]],
        "transmitters_last_min": integer((st.get("kpi") or {}).get("transmitters_last_min")),
        "kpi": clean({k: num((st.get("kpi") or {}).get(k)) for k in (
            "frames_per_s", "data_per_s", "encrypted_pct", "retry_pct", "signal_dbm")}),
        "raw_file": st.get("raw_file"),
        "log": [mask(x, known) for x in (st.get("log") or [])[-50:]],
    })


def to_heartbeat(st, now):
    channel, width = st.get("channel"), st.get("width")
    ch = str(channel)
    return clean({
        "sent_at": now, "running": bool(st.get("running")), "uptime_s": integer(st.get("uptime_s")),
        "frames_total": integer(st.get("frames_total")), "restarts": integer(st.get("restarts")),
        "iface": st.get("iface"), "channel": f"{channel} {width or ''}".strip() if channel else None,
        "width": width, "disk_free_gb": num(st.get("disk_free_gb")), "raw_dir_mb": num(st.get("raw_dir_mb")),
        "dfs_warning": bool(st.get("dfs_warning")), "model_ready": bool(st.get("model_ready")),
        "model_trusted": bool((st.get("brain") or {}).get("a_trusted")),
        "software_version": "minipc-bridge", "error": mask(st.get("error"), known_bssids(st)),
        "access_points": [clean({
            "bssid": a["bssid"].lower(), "ssid": a.get("ssid") or None, "channel": int(ch) if ch.isdigit() else None,
            "signal_dbm": num(a.get("signal")), "last_seen": now,
        }) for a in st.get("aps") or []],
    })


def to_training(t):
    p, raw, wd, lc = t["policy"], t.get("raw") or {}, t.get("would_delete") or {}, t.get("last_cleanup") or {}
    keep = lambda r: {"enabled": bool(r["enabled"]), "days": int(r["days"])}     # noqa: E731
    return clean({
        "now": int(t["now"]),
        "policy": clean({
            "mode": p["mode"], "days": int(p["days"]), "chosen": p.get("chosen") or [],
            "excludes": [clean({"start": int(e["start"]), "end": int(e["end"]),
                                "reason": mask(e.get("reason"), set(), 80),
                                "auto": bool(e["auto"]) if "auto" in e else None})
                         for e in p.get("excludes") or []],
            "pause_until": integer(p.get("pause_until")),
            "raw_retention": keep(p["raw_retention"]), "feat_retention": keep(p["feat_retention"]),
        }),
        "policy_text": t.get("policy_text"), "paused": bool(t.get("paused")), "min_days": integer(t.get("min_days")),
        "days": [{"date": d["date"], "weekday": int(d["weekday"]), "hour_secs": [int(x) for x in d["hour_secs"]],
                  "seconds": int(d["seconds"]), "flagged": int(d["flagged"]), "selected": int(d["selected"])}
                 for d in t.get("days") or []],
        "selected_seconds": integer(t.get("selected_seconds")), "coverage": num(t.get("coverage")),
        "trained_on": integer(t.get("trained_on")), "raw_files": integer(raw.get("files")),
        "raw_bytes": integer(raw.get("bytes")), "features_bytes": integer(t.get("features_bytes")),
        "would_delete_files": integer(wd.get("raw_files")), "would_delete_bytes": integer(wd.get("raw_bytes")),
        "would_delete_rows": integer(wd.get("feature_rows")), "last_cleanup_day": lc.get("day"),
        "cleanup_hour": integer(t.get("cleanup_hour")),
    })


def to_windows(st, after):
    """Per-second counters newer than `after`. The last seconds are sent again
    because the model score of a second can arrive a little later."""
    ser = st.get("series") or {}
    out = []
    for i, win in enumerate(ser.get("win") or []):
        if win <= after - 10:
            continue
        feats = {k: num(ser[k][i]) for k in SERIES if k in ser and num(ser[k][i]) is not None}
        score = num(ser["a_score"][i]) if "a_score" in ser else None
        out.append(clean({"win": int(win), "features": feats, "a_score": score}))
    return out[-600:]


def mask_deep(v, known):
    if isinstance(v, dict):
        return {k: mask_deep(x, known) for k, x in v.items()}
    if isinstance(v, list):
        return [mask_deep(x, known) for x in v]
    return mask(v, known, 2000) if isinstance(v, str) else v


def to_alerts(st):
    known = known_bssids(st)
    out = []
    for a in st.get("alerts") or []:
        e = normalise_alert(a)
        # new_bssids are access points by definition
        ok = known | {str(b).lower() for b in (e.get("details") or {}).get("new_bssids") or []}
        e["explain"] = mask_deep(e["explain"], ok)
        if "details" in e:
            e["details"] = mask_deep(e["details"], ok)
        out.append(e)
    return out


class HTTPStatus(RuntimeError):
    def __init__(self, what, code, text):
        super().__init__(f"{what}: HTTP {code} {text[:300]}")
        self.code, self.text = code, text


class SSHSensor:
    """The Mini PC's app, reached by running curl there."""

    def __init__(self, host):
        self.host = host

    def _argv(self, cmd):
        return ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", self.host, cmd]

    def _ssh(self, cmd, data=None, stdout=subprocess.PIPE, timeout=90):
        r = subprocess.run(self._argv(cmd),
                           input=data if data is not None else b"", stdout=stdout, stderr=subprocess.PIPE, timeout=timeout)
        if r.returncode:
            raise RuntimeError(f"ssh: {r.stderr.decode(errors='replace').strip()[:300]}")
        return r.stdout

    def call(self, path, body=None):
        """GET, or POST when body is given. Paths are constants or contain a checked capture id."""
        post = " -X POST -H 'Content-Type: application/json' --data-binary @-" if body is not None else ""
        out = self._ssh(f"curl -sS -m 60{post} -w '\\n%{{http_code}}' 'http://127.0.0.1:5000{path}'",
                        json.dumps(body).encode() if body is not None else None)
        text, _, code = out.decode("utf-8", "replace").rpartition("\n")
        if code != "200":
            raise HTTPStatus(path, int(code), text)
        return json.loads(text)

    def download(self, path, dst):
        with open(dst, "wb") as f:
            self._ssh(f"curl -sS --fail -m 1700 'http://127.0.0.1:5000{path}'", stdout=f, timeout=1800)

    def clock_offset(self):
        """Mini PC clock minus this computer's clock, in seconds (best of 5 round trips)."""
        p = subprocess.Popen(self._argv("while read x; do date +%s.%N; done"), stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        try:
            best = None
            for _ in range(5):
                t0 = time.time()
                p.stdin.write(b"\n")
                p.stdin.flush()
                line = p.stdout.readline()
                t1 = time.time()
                if not line:
                    raise RuntimeError("could not read the sensor clock")
                if best is None or t1 - t0 < best[0]:
                    best = (t1 - t0, float(line) - (t0 + t1) / 2)
            return best[1]
        finally:
            p.kill()
            p.wait()

    def arm_watchdog(self, seconds, monitor):
        """Leave a timer on the Mini PC that starts the live monitor; returns its process id."""
        body = json.dumps(monitor)
        if not re.fullmatch(r'[A-Za-z0-9 _+:,.{}"-]+', body):
            raise RuntimeError("unexpected monitor settings")
        api = "http://127.0.0.1:5000/api/monitor"
        script = (f"echo $$; exec >/dev/null 2>&1; sleep {int(seconds)}; for i in $(seq 60); do "
                  f"curl -s -m 60 {api}/status | grep -Eq '\"running\": ?true' && exit; "
                  f"curl -s -m 60 -X POST -H Content-Type:application/json -d '{body}' {api}/start; sleep 10; done")
        # The script travels on stdin, so no shell on the way can change its quotes.
        # The timer prints its own id once it is detached, and $(...) waits for that.
        out = self._ssh('s=$(cat); p=$(setsid -f sh -c "$s" </dev/null); echo $p', script.encode())
        return int(out)

    def disarm_watchdog(self, pid):
        # setsid makes the timer a group leader: stop it together with its sleep.
        self._ssh(f"kill -- -{int(pid)} 2>/dev/null; true")


class Server:
    def __init__(self, url, key, ca_file):
        self.url, self.key = url.rstrip("/"), key
        self.ctx = ssl.create_default_context(cafile=ca_file)

    def request(self, method, path, data=None, headers=None, timeout=30):
        req = urllib.request.Request(f"{self.url}/api/v1/ingest/{path}", data=data, method=method,
                                     headers={"X-Device-Key": self.key, **(headers or {})})
        try:
            with urllib.request.urlopen(req, timeout=timeout, context=self.ctx) as r:
                return r.read()
        except urllib.error.HTTPError as e:
            raise HTTPStatus(f"{method} {path}", e.code, e.read(300).decode(errors="replace")) from None

    def post(self, path, body):
        return self.request("POST", path, json.dumps(body, allow_nan=False).encode(), {"Content-Type": "application/json"})

    def job(self):
        return json.loads(self.request("GET", "captures"))

    def upload(self, capture_id, path, sha):
        with open(path, "rb") as f:
            self.request("PUT", f"captures/{capture_id}/file", f.read(),
                         {"Content-Type": "application/octet-stream", "X-Content-SHA256": sha}, timeout=600)


class CaptureRunner:
    """Runs one capture at a time. Its progress is kept in a file, so a restarted
    bridge continues the same capture and always gives the adapter back."""

    def __init__(self, sensor, server, state_file, pseudo_key, poll=JOB_EVERY):
        self.sensor, self.server, self.state_file = sensor, server, state_file
        self.pseudo_key, self.poll = pseudo_key, poll
        self.thread = None

    # ------------------------------------------------------------ state
    def _load(self):
        try:
            with open(self.state_file, encoding="utf-8") as f:
                return json.load(f)
        except (OSError, ValueError):
            return None

    def _save(self, st):
        tmp = self.state_file + ".tmp"
        with open(tmp, "w", encoding="utf-8") as f:
            json.dump(st, f)
        os.replace(tmp, self.state_file)

    def _clear(self):
        if os.path.exists(self.state_file):
            os.remove(self.state_file)

    def busy(self):
        return self.thread is not None and self.thread.is_alive()

    def tick(self):
        """Start (or continue) work if there is any."""
        if self.busy():
            return
        st = self._load()
        if st is None:
            cap = self.server.job().get("capture")
            if not cap:
                return
            if cap["state"] != "queued":            # started by a bridge whose state file is gone
                self._report(cap["id"], "failed", message="The bridge lost track of this capture.")
                return
            st = {"capture": cap}
        self.thread = threading.Thread(target=self._guarded, args=(st,), daemon=True)
        self.thread.start()

    def _report(self, cid, state, **extra):
        self.server.post(f"captures/{cid}/report", {"state": state, **clean(extra)})

    def _report_retry(self, cid, state, **extra):
        """For reports that must arrive: wait out a server restart (a conflict is final)."""
        for i in range(40):
            try:
                return self._report(cid, state, **extra)
            except HTTPStatus as e:
                if e.code < 500:
                    log(f"capture {cid}: {e}")
                    return None
            except OSError:
                pass
            time.sleep(min(15, self.poll * (i + 1)))
        return None

    # ------------------------------------------------------------- work
    def _guarded(self, st):
        cid = st["capture"]["id"]
        if "monitor" not in st:
            try:
                self._report(cid, "starting")       # atomic claim; a cancelled capture is refused
            except Exception as e:
                log(f"capture {cid}: not started: {e}")
                return
            st["monitor"] = None
            self._save(st)
        result, info = "failed", {}
        try:
            if not st.get("edge_id"):
                self._begin(st)
            info = self._record(st)
            result = "saving"
        except Exception as e:
            log(f"capture {cid}: {e}")
            info = {"message": mask(e, set(), 400)}
            self._stop_edge(st)
        self._report_retry(cid, result, **info)
        # Detection first, the upload can wait.
        tail = threading.Thread(target=self._resume, args=(st,), daemon=True)
        tail.start()
        if result == "saving":
            try:
                note = self._deliver(st)
                self._report_retry(cid, "done", message=note)
                result = "done"
            except Exception as e:
                log(f"capture {cid}: {e}")
                result = "failed"
                self._report_retry(cid, "failed", message=mask(f"{e}. The recording is still on the sensor.", set(), 400))
        tail.join()
        if st["monitor"]:
            self._report_retry(cid, result, detection_resumed=True)
        self._clear()
        log(f"capture {cid}: {result}")

    def _begin(self, st):
        cap, now = st["capture"], self.sensor.call("/api/monitor/status")
        iface = now.get("iface") or ""
        if not iface or iface.startswith("replay:"):
            raise RuntimeError("the sensor's Wi-Fi interface is not known; start the live monitor once")
        if now.get("running"):
            st["monitor"] = {"interface": iface, "channel": str(now["channel"]), "width": now.get("width") or ""}
            self._save(st)
            # The timer is set before the monitor stops, so it can never stay off.
            st["watchdog"] = self.sensor.arm_watchdog(cap["duration_s"] + WATCHDOG_MARGIN, st["monitor"])
            self._save(st)
            self.sensor.call("/api/monitor/stop", {})
        field = cap["profile"] == "field"
        st["edge_id"] = self.sensor.call("/capture", {
            "interface": iface, "llc_snap_dispatch": True, "compress": True,
            "channel": str(cap["channel"]), "width": cap["width"], "duration": cap["duration_s"],
            "max_packets": None if field else cap.get("max_packets"),
            "profile": "field" if field else "default", "experiment": cap.get("experiment") or "",
        })["capture_id"]
        if not re.fullmatch(r"[0-9a-f-]{36}", st["edge_id"]):
            raise RuntimeError("unexpected capture id")
        self._save(st)

    def _stop_edge(self, st):
        """Best effort: give the adapter back after an error."""
        if st.get("edge_id"):
            try:
                self.sensor.call(f"/stop/{st['edge_id']}", {})
            except Exception as e:
                log(f"could not stop the capture: {e}")

    def _record(self, st):
        cid, errors, stopping = st["capture"]["id"], 0, False
        while True:
            try:
                s = self.sensor.call(f"/status/{st['edge_id']}")
                errors = 0
            except HTTPStatus as e:
                if e.code == 404:
                    raise RuntimeError("the sensor's app restarted during the capture") from None
                raise
            except Exception:
                errors += 1
                if errors > 20:
                    raise
                time.sleep(self.poll)
                continue
            if s["status"] == "error":
                raise RuntimeError(s.get("error") or "the capture failed on the sensor")
            if s["status"] == "done":
                return {"packets": s["packets_captured"], "filename": s["csv_filename"]}
            if not stopping:
                stop = False
                try:
                    self._report(cid, "capturing", packets=s["packets_captured"])
                    cap = self.server.job().get("capture")
                    stop = cap is None or cap["id"] != cid or cap["stop_requested"]
                except HTTPStatus as e:
                    stop = e.code == 409            # closed on the server
                except OSError:
                    pass                            # server away: the time limit still ends the capture
                if stop:
                    self.sensor.call(f"/stop/{st['edge_id']}", {})
                    stopping = True
            time.sleep(self.poll)

    def _resume(self, st):
        mon = st.get("monitor")
        if not mon:
            return
        warned = False
        while True:
            try:
                if not self.sensor.call("/api/monitor/status").get("running"):
                    self.sensor.call("/api/monitor/start", mon)
                break
            except HTTPStatus as e:
                if "already running" in e.text:     # the status can be a second old
                    break
                err = e
            except Exception as e:
                err = e
            log(f"could not start the live monitor, trying again: {err}")
            if not warned:
                warned = True
                try:
                    self._report(st["capture"]["id"], "saving", detection_resumed=False)
                except Exception:
                    pass
            time.sleep(max(1.0, self.poll * 3))
        log("live monitor is running again")
        if st.get("watchdog"):
            try:
                self.sensor.disarm_watchdog(st["watchdog"])
            except Exception as e:                  # harmless: it exits when it sees the monitor running
                log(f"could not cancel the timer: {e}")

    def _deliver(self, st):
        """Copy the marks to the sensor, then upload a pseudonymised copy of the packets."""
        cid, eid = st["capture"]["id"], st["edge_id"]
        with tempfile.TemporaryDirectory(prefix="wids-capture-") as tmp:
            if st["capture"]["profile"] == "field":
                job = self.server.job()
                marks = (job.get("capture") or {}).get("marks") or []
                if marks and not st.get("marked"):
                    # Marks carry the server's clock; packets carry the sensor's clock.
                    offset = time.time() - job["server_time_ms"] / 1000 + self.sensor.clock_offset()
                    for m in marks:
                        self.sensor.call(f"/capture/{eid}/ground_truth", {
                            "action": "add", "attack": m["attack"], "pmf": m["pmf"], "notes": m["notes"],
                            "start": epoch(m["start"]) + offset, "end": epoch(m["end"]) + offset})
                    st["marked"] = True
                    self._save(st)
                gt = os.path.join(tmp, "gt.csv")
                self.sensor.download(f"/download/{eid}?file=ground_truth", gt)
                with open(gt, encoding="utf-8") as f:
                    self._report(cid, "saving", ground_truth_csv=f.read())
            raw, out = os.path.join(tmp, "raw.csv.gz"), os.path.join(tmp, "out.csv.gz")
            self.sensor.download(f"/download/{eid}?file=csv", raw)
            sha = pseudonymise_chunk(raw, out, self.pseudo_key)
            size = os.path.getsize(out)
            if size > MAX_UPLOAD:
                return f"Too large to upload ({size / 2**20:.0f} MB, limit 64 MB). The recording is on the sensor."
            self.server.upload(cid, out, sha)
        return None


def epoch(iso):
    return datetime.datetime.fromisoformat(iso.replace("Z", "+00:00")).timestamp()


def log(msg):
    print(f"{datetime.datetime.now():%Y-%m-%d %H:%M:%S} {msg}", flush=True)


class Feed:
    """Monitor status -> server."""

    def __init__(self, sensor, server, training_interval):
        self.sensor, self.server, self.training_interval = sensor, server, training_interval
        self.last_win, self.sent, self.next_training = 0, {}, 0.0

    def send(self):
        st, now = self.sensor.call("/api/monitor/status"), int(time.time())
        self.server.post("heartbeats", to_heartbeat(st, now))
        self.server.post("status", to_status(st, now))
        wins = to_windows(st, self.last_win)
        if wins:
            self.server.post("features", {"feature_version": 0, "windows": wins})    # 0 = a subset
            self.last_win = wins[-1]["win"]
        alerts = [a for a in to_alerts(st) if self.sent.get(a["edge_event_id"]) != a["end"]]
        if alerts:
            self.server.post("alerts", {"alerts": alerts})
            self.sent.update((a["edge_event_id"], a["end"]) for a in alerts)
            log(f"{len(alerts)} alerts sent")
        if time.monotonic() >= self.next_training:
            self.server.post("training", to_training(self.sensor.call("/api/monitor/training")))
            self.next_training = time.monotonic() + self.training_interval
            log("training info sent")


def secret_file(path):
    """Key for the pseudonyms. Kept, so one phone gets the same code in every file."""
    if not os.path.exists(path):
        with open(path, "w", encoding="utf-8") as f:
            f.write(secrets.token_hex(32))
    with open(path, encoding="utf-8") as f:
        return f.read().strip().encode()


def main():
    ap = argparse.ArgumentParser(description="Bridge the Mini PC's app to wids-backend")
    ap.add_argument("--ssh", required=True, help="user@host of the Mini PC (key login)")
    ap.add_argument("--url", default="https://localhost")
    ap.add_argument("--key-file", required=True, help="file holding the device API key; its folder keeps the bridge's state")
    ap.add_argument("--ca-file", help="CA certificate of the server")
    ap.add_argument("--interval", type=float, default=15)
    ap.add_argument("--training-interval", type=float, default=3600)
    ap.add_argument("--allow-capture", action="store_true", help="run captures started by an admin (pauses detection)")
    a = ap.parse_args()
    with open(a.key_file, encoding="utf-8") as f:
        server = Server(a.url, f.read().strip(), a.ca_file)
    sensor = SSHSensor(a.ssh)
    feed, runner, ok_before = Feed(sensor, server, a.training_interval), None, None
    if a.allow_capture:
        base = os.path.splitext(os.path.abspath(a.key_file))[0]
        runner = CaptureRunner(sensor, server, base + ".capture.json", secret_file(base + ".pseudonym.key"))

        def jobs():
            while True:
                try:
                    runner.tick()
                except Exception as e:
                    log(f"capture jobs: {e}")
                    time.sleep(10)
                time.sleep(JOB_EVERY)
        threading.Thread(target=jobs, daemon=True).start()
    while True:
        started, ok = time.monotonic(), True
        try:
            feed.send()
        except Exception as e:      # keep going: the Mini PC or the server may be restarting
            ok = False
            log(f"error: {e}")
        if ok and ok_before is not True:
            log("status sent")
        ok_before = ok
        time.sleep(max(2.0, a.interval - (time.monotonic() - started)))


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        pass
