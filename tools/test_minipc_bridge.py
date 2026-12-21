"""python -m pytest tools   (needs wids-edge checked out next to wids-backend)"""
import csv
import gzip
import json
import os
import sys
import time

import pytest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import minipc_bridge as mb  # noqa: E402

EID = "0f8fad5b-d9cb-469f-a165-70867728950e"
PHONE, AP, NEW_AP = "3c:22:fb:11:22:33", "a8:bd:27:00:00:01", "a8:bd:27:00:00:99"


class FakeSensor:
    """Mini PC: one adapter, shared by the monitor and the capture."""

    def __init__(self, running=True):
        self.running, self.capture, self.calls = running, None, []
        self.error = self.offline = self.forgot = None
        self.start_failures = 0
        self.polls_to_done = 2
        self.watchdog = None
        self.marks = []

    def call(self, path, body=None):
        self.calls.append(path)
        if self.offline and self.offline(path):
            raise RuntimeError("ssh: timed out")
        if path == "/api/monitor/status":
            return {"running": self.running, "iface": "wlan1", "channel": "100", "width": "HT40+"}
        if path == "/api/monitor/stop":
            self.running = False
            return {}
        if path == "/api/monitor/start":
            assert body == {"interface": "wlan1", "channel": "100", "width": "HT40+"}
            assert self.capture != "capturing", "monitor started while the adapter was recording"
            if self.start_failures:
                self.start_failures -= 1
                raise mb.HTTPStatus(path, 400, "busy")
            self.running = True
            return {}
        if path == "/capture":
            assert not self.running, "capture started while the monitor used the adapter"
            if self.error == "refused":
                raise mb.HTTPStatus(path, 400, f"no adapter {PHONE}")
            self.capture, self.request = "capturing", body
            return {"capture_id": EID}
        if path == f"/stop/{EID}":
            self.capture = "done"
            return {}
        if path == f"/status/{EID}":
            if self.forgot:
                self.capture = None
                raise mb.HTTPStatus(path, 404, "")
            if self.error == "adapter":
                self.capture = "error"
            self.polls_to_done -= 1
            if self.polls_to_done <= 0 and self.capture == "capturing":
                self.capture = "done"
            return {"status": self.capture, "packets_captured": 7, "csv_filename": "capture_1.csv.gz", "error": "not in monitor mode"}
        if path == f"/capture/{EID}/ground_truth":
            self.marks.append(body)
            return {}
        raise AssertionError(path)

    def download(self, path, dst):
        if path.endswith("ground_truth"):
            with open(dst, "w") as f:
                f.write("start_epoch,end_epoch,attack,notes\n")
            return
        with gzip.open(dst, "wt", newline="") as f:
            csv.writer(f).writerows([["wlan.ta", "wlan.bssid", "wlan.ssid", "wlan.fc.type", "wlan.fc.subtype"],
                                     [PHONE, AP, "home wifi", "0", "4"], [AP, AP, "KUWIN", "0", "8"]])

    def clock_offset(self):
        return 100.0

    def arm_watchdog(self, seconds, monitor):
        assert self.running, "the timer must be set before the monitor stops"
        self.watchdog = seconds
        return 1234

    def disarm_watchdog(self, pid):
        self.watchdog = None


class FakeServer:
    def __init__(self, **cap):
        self.cap = {"id": 5, "state": "queued", "stop_requested": False, "profile": "quick", "channel": 100, "width": "HT40+",
                    "duration_s": 60, "max_packets": 1000, "marks": [], **cap}
        self.reports, self.uploaded, self.down = [], None, 0

    def job(self):
        open_ = self.cap["state"] in ("queued", "starting", "capturing", "saving")
        return {"server_time_ms": int(time.time() * 1000), "capture": json.loads(json.dumps(self.cap)) if open_ else None}

    def post(self, path, body):
        assert path == "captures/5/report"
        if self.down:
            self.down -= 1
            raise ConnectionRefusedError
        if self.cap["state"] in ("cancelled", "failed") and body["state"] != self.cap["state"]:
            raise mb.HTTPStatus(path, 409, "closed")
        self.cap["state"] = body["state"]
        self.reports.append(body)

    def upload(self, cid, path, sha):
        with gzip.open(path, "rt") as f:
            self.uploaded = f.read()


def run(tmp_path, sensor, server):
    r = mb.CaptureRunner(sensor, server, str(tmp_path / "state.json"), b"k", poll=0.01)
    r.tick()
    if r.thread:
        r.thread.join(20)
        assert not r.thread.is_alive()
    return r


def finished(tmp_path, sensor, server, state):
    assert server.cap["state"] == state
    assert sensor.running, "detection was not restored"
    assert sensor.watchdog is None
    assert server.reports[-1].get("detection_resumed") is True
    assert not (tmp_path / "state.json").exists()


def test_quick_capture(tmp_path):
    sensor, server = FakeSensor(), FakeServer()
    run(tmp_path, sensor, server)
    finished(tmp_path, sensor, server, "done")
    assert sensor.request["max_packets"] == 1000 and sensor.request["profile"] == "default"
    assert PHONE not in server.uploaded and "home wifi" not in server.uploaded
    assert AP in server.uploaded and "KUWIN" in server.uploaded


def test_field_marks_use_the_sensor_clock(tmp_path):
    mark = {"id": 1, "attack": "Deauth", "pmf": "off", "notes": "x", "start": "2026-12-20T10:00:00Z", "end": "2026-12-20T10:00:30Z"}
    sensor, server = FakeSensor(), FakeServer(profile="field", max_packets=None, marks=[mark])
    run(tmp_path, sensor, server)
    finished(tmp_path, sensor, server, "done")
    m = sensor.marks[0]
    assert m["start"] == pytest.approx(mb.epoch(mark["start"]) + 100, abs=0.1)
    assert m["end"] - m["start"] == pytest.approx(30)
    assert any("ground_truth_csv" in r for r in server.reports)


@pytest.mark.parametrize("error", ["refused", "adapter"])
def test_sensor_error_restores_detection(tmp_path, error):
    sensor, server = FakeSensor(), FakeServer()
    sensor.error = error
    run(tmp_path, sensor, server)
    finished(tmp_path, sensor, server, "failed")
    assert PHONE not in json.dumps(server.reports)


def test_app_restart_during_capture(tmp_path):
    sensor, server = FakeSensor(), FakeServer()
    sensor.forgot = True
    run(tmp_path, sensor, server)
    finished(tmp_path, sensor, server, "failed")


def test_monitor_start_is_retried(tmp_path, monkeypatch):
    monkeypatch.setattr(mb.time, "sleep", lambda s: None)
    sensor, server = FakeSensor(), FakeServer()
    sensor.start_failures = 3
    run(tmp_path, sensor, server)
    finished(tmp_path, sensor, server, "done")


def test_already_running_counts_as_restored(tmp_path):
    sensor, server = FakeSensor(), FakeServer()
    real = sensor.call

    def call(path, body=None):
        out = real(path, body)
        if path == "/api/monitor/start":
            raise mb.HTTPStatus(path, 400, '{"error":"already running"}')
        return out
    sensor.call = call
    run(tmp_path, sensor, server)
    finished(tmp_path, sensor, server, "done")
    assert sensor.calls.count("/api/monitor/start") == 1


def test_stop_request_and_server_outage(tmp_path):
    sensor, server = FakeSensor(), FakeServer()
    sensor.polls_to_done = 10**9
    real_post = server.post

    def post(path, body):
        real_post(path, body)
        if body["state"] == "capturing":
            server.cap["stop_requested"], server.down = True, 2
    server.post = post
    run(tmp_path, sensor, server)
    finished(tmp_path, sensor, server, "done")
    assert f"/stop/{EID}" in sensor.calls


def test_cancelled_before_claim_never_touches_the_sensor(tmp_path):
    sensor, server = FakeSensor(), FakeServer()
    r = mb.CaptureRunner(sensor, server, str(tmp_path / "state.json"), b"k", poll=0.01)
    server.job = lambda: {"server_time_ms": 0, "capture": {**server.cap, "state": "queued"}}
    server.cap["state"] = "cancelled"
    r.tick()
    r.thread.join(5)
    assert sensor.calls == [] and sensor.running and r._load() is None


def test_bridge_restart_continues_the_capture(tmp_path):
    sensor, server = FakeSensor(running=False), FakeServer(state="capturing")
    sensor.capture = "capturing"
    (tmp_path / "state.json").write_text(json.dumps({
        "capture": server.cap, "edge_id": EID, "watchdog": 1234,
        "monitor": {"interface": "wlan1", "channel": "100", "width": "HT40+"}}))
    run(tmp_path, sensor, server)
    finished(tmp_path, sensor, server, "done")
    assert "/capture" not in sensor.calls


def test_monitor_that_was_off_stays_off(tmp_path):
    sensor, server = FakeSensor(running=False), FakeServer()
    run(tmp_path, sensor, server)
    assert server.cap["state"] == "done" and not sensor.running


def test_status_hides_client_addresses():
    st = {"aps": [{"bssid": AP}], "log": [f"kicked {PHONE} from {AP}"],
          "alerts": [{"start": 10, "end": 12, "seconds": 3, "detector": "B", "types": ["x"], "confidence": "low (still learning)",
                      "features": {}, "explain": [f"{PHONE} sent 5"], "details": {"new_bssids": [NEW_AP], "client": PHONE}}]}
    a = mb.to_alerts(st)[0]
    assert a["edge_event_id"] == "10-B" and a["confidence"] == "low"
    assert PHONE not in json.dumps([a, mb.to_status(st, 1)]) and NEW_AP in json.dumps(a)


def test_windows_only_new_seconds_and_no_nan():
    st = {"series": {"win": [100, 101, 150], "frames": [1, 2, 3], "a_score": [0.5, None, float("nan")]}}
    assert mb.to_windows(st, 0)[0] == {"win": 100, "features": {"frames": 1.0}, "a_score": 0.5}
    assert mb.to_windows(st, 150) == [{"win": 150, "features": {"frames": 3.0}}]
