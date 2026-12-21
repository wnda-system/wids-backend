# Deploying the WNDA central stack

The whole central system runs on one host with Docker Compose:

| Service | What it is |
|---|---|
| `caddy` | HTTPS on ports 80/443. Serves the dashboard and proxies `/api` to `serve`. |
| `serve` | Go API |
| `worker` | Background jobs: webhooks, sensor-offline checks, retention |
| `migrate` | Applies database migrations once at start-up, then exits |
| `postgres` | PostgreSQL 18. Reachable only inside the Compose network. |

The data lives in named volumes: `pgdata` (database), `blobs` (alert evidence files) and `caddy_data` (TLS keys and the local CA). Moving to another machine means copying this folder, `.env` and a backup. No code changes.

## Requirements

- Docker with Compose v2. On Windows, use Docker Desktop with the WSL 2 backend.
- `wids-backend` and `wids-frontend` checked out next to each other:
  ```
  wnda-system/
  ├─ wids-backend/   ← this repo (run commands from wids-backend/deploy)
  └─ wids-frontend/
  ```

## First start

```bash
cd wids-backend/deploy
cp .env.example .env          # set POSTGRES_PASSWORD, WIDS_SITES, WIDS_PUBLIC_ORIGIN
docker compose up -d --build
docker compose ps             # serve should become "healthy"

# create the first admin account (prompts for the password)
docker compose exec serve /wids user create --username admin --role admin

# register a sensor; the API key is printed once, so store it safely
docker compose exec serve /wids device create --name sensor-ch100
```

Open `https://localhost`. The browser warns about the certificate until you trust Caddy's local CA (next section).

## Trust the local CA

Caddy issues certificates from its own CA. Export the root certificate once:

```bash
docker compose cp caddy:/data/caddy/pki/authorities/local/root.crt ./caddy-root.crt
```

- **Windows browsers:** double-click `caddy-root.crt` → Install Certificate → Local Machine → "Trusted Root Certification Authorities".
- **Sensor (mini PC):** copy the file to `/etc/wifi-capture/caddy-root.crt` and set `"ca_file"` in `/etc/wifi-capture/backend.json`. See `wids-edge/mo_app/ops/README.md`.

`caddy_data` keeps the CA. Removing that volume creates a new CA, and the root must then be distributed again.

## Letting the sensor reach this machine

1. Add this machine's LAN IP to `.env`, then run `docker compose up -d`:
   ```
   WIDS_SITES=localhost, 192.168.1.50
   WIDS_PUBLIC_ORIGIN=https://localhost,https://192.168.1.50
   ```
2. Windows only: allow inbound HTTPS on private networks, in an elevated PowerShell:
   ```powershell
   New-NetFirewallRule -DisplayName "WNDA HTTPS" -Direction Inbound -Protocol TCP -LocalPort 443 -Profile Private -Action Allow
   ```
3. On the sensor:
   ```bash
   curl --cacert /etc/wifi-capture/caddy-root.crt https://192.168.1.50/api/v1/healthz
   ```

A laptop's IP changes between networks. When it does, update `WIDS_SITES`, `WIDS_PUBLIC_ORIGIN` and the sensor's `url`. While the server is unreachable, the sensor keeps data in its spool and sends it once the connection is back.

## Test without a sensor

The simulator in `wids-edge` sends synthetic traffic and attacks through the same client code the sensor uses:

```bash
python wids-edge/tools/sim_sensor.py --url https://localhost --ca-file caddy-root.crt \
  --key <device key> --device-name sim --synthetic --attack-every 120 --duration 600
```

## Mini PC bridge (nothing installed on the Mini PC)

Until `backend_client.py` runs on the Mini PC, `tools/minipc_bridge.py` feeds the
server from this computer. It reaches the Mini PC's own app (`127.0.0.1:5000`)
with `curl` over SSH and needs `wids-edge` checked out next to `wids-backend`.

- Every 15 s: heartbeat, model status, per-second traffic counters and alerts.
- Every hour: training info.
- With `--allow-capture`: runs the packet captures an admin starts on the
  **Packet capture** page. The sensor has one adapter, so the bridge pauses live
  detection, records with the app's own capture code, then starts detection again.
  Before it pauses detection it leaves a timer on the Mini PC that restarts it,
  even if this computer goes away mid-capture.

Client MAC addresses are masked in status text and replaced by HMAC codes in
uploaded packets (key kept in `<key-file>.pseudonym.key`). The original recording
stays on the Mini PC. Quick captures are limited to 1 hour and 100,000 packets;
uploads to 64 MB.

```bash
# from wids-backend/, with SSH key login to the Mini PC
python tools/minipc_bridge.py --ssh user@host --key-file device.key \
    --ca-file deploy/caddy-root.crt --allow-capture
python -m pytest tools            # bridge tests
```

The bridge only runs while this computer is on. Stop it once `backend_client.py`
runs on the Mini PC.

## Everyday commands

```bash
docker compose logs -f serve worker   # follow logs
docker compose up -d --build          # update after pulling new code
docker compose down                   # stop (data volumes are kept)
```

## Backup and restore

```bash
./backup.sh                 # → backups/wids-<time>.dump + wids-<time>-blobs.tar.gz
./restore.sh backups/wids-<time>.dump
```

Run these from Git Bash or WSL on Windows. Copy backups off this machine. They contain pseudonymised network data, so treat them as personal data under PDPA.

## Moving to a VM

1. On the VM: install Docker, clone both repos side by side, copy `.env` and set the new host name or IP.
2. Here: `./backup.sh`. Copy the two files to the VM.
3. On the VM: `docker compose up -d --build`, then `./restore.sh backups/wids-<time>.dump`.
4. Point the sensor's `url` (and `ca_file`, if the CA changed) at the VM.

With a real certificate, for example from the university, replace `tls internal` in the `Caddyfile` with the certificate files and drop `local_certs`.
