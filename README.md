# wids-backend

Central service of [WNDA System](https://github.com/wnda-system). It receives data from the capture device, runs the detection pipeline, stores results and serves the dashboard API.

> 🚧 **Status:** MVP running locally. Not implemented yet: `wids mac lookup`, raw-data requests, `/metrics`, `GET /models`, `/api/docs`.

## Stack

| Concern | Choice |
|---|---|
| Language | Go |
| HTTP | Gin + [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen) (strict server) |
| API contract | OpenAPI 3.0 (`api/openapi.yaml`) — the single source of truth |
| Database | PostgreSQL 18, [sqlc](https://sqlc.dev/) + pgx, migrations with [goose](https://github.com/pressly/goose) |
| Background jobs | [River](https://riverqueue.com/) (Postgres-backed queue) |
| File storage | `BlobStore` interface. Local filesystem on a Docker volume for now. An S3-compatible store or Azure Blob can replace it later without other code changes. MinIO is not used: its community edition stopped shipping images in Oct 2025, and the repo was archived in 2026. |
| Config / logs | Environment variables ([caarlos0/env](https://github.com/caarlos0/env)), structured logs with `log/slog` |
| Errors | [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) Problem Details |

## How it works

```
capture device (capture + ML + raw ring buffer)
   │  features + detections, heartbeats, evidence chunks   (outbound HTTPS only)
   ▼
 serve ──► PostgreSQL ◄── worker
   │          │   │          │
   │          │   └─ NOTIFY ─┘ (new alert)
   │          └─ BlobStore (evidence files)
   ▼
dashboard ◄── REST + SSE
```

- **`serve`** accepts requests and answers quickly.
- **`worker`** picks up jobs from the queue. It turns the device's detection results into new or updated alerts, and runs retention jobs.
- New alerts reach the dashboard instantly through Postgres `LISTEN/NOTIFY` and Server-Sent Events.
- Detection and ML inference run on the capture device. The server stores and presents the results. `wids-ml-service` is optional, kept for possible server-side models later.
- The device always opens the connection. The server never connects to the device, so the device needs no open inbound port.

## Data and file storage

Raw capture data stays on the device. The server keeps only results and the evidence behind alerts.

| Data | Where | Retention |
|---|---|---|
| Raw CSV chunks: 5-minute gzip files, client MACs pseudonymised, about 1 GB/day | **Capture device**, in a ring buffer | 3–7 days, overwritten |
| Per-second features and on-device detection scores | PostgreSQL, plain table (one row per device per second) | 30–90 days (worker deletes old rows in batches) |
| Alerts, AP classifications, devices, users, audit log | PostgreSQL | Long-term |
| Evidence chunks: the raw chunks covering an alert's time window | BlobStore (`evidence/<alert_id>/…`) | As long as the alert, e.g. 90 days |
| Raw chunks an admin requested on demand | BlobStore (`requests/<request_id>/…`) | A few days |
| Index of every stored file: key, device, time range, sha256, size | PostgreSQL (`blobs`) | Same as the file |

- **Evidence upload:** when the device raises an alert, it uploads the chunks for that time window to `PUT /ingest/chunks/{id}`.
- **On-demand pull (later):** an admin requests a time window from the dashboard. The device receives the request in its next heartbeat response, then uploads the chunks. This works only while the device still holds that window.
- **Retention:** a periodic River job deletes expired files from both the `blobs` table and the BlobStore.
- **Privacy:** client MAC addresses are pseudonymised (HMAC) on the device before anything leaves it. Probe-request SSIDs are dropped or hashed. Neither the database nor the files ever hold a raw client MAC.
- **Not stored:** full pcaps and frontend assets. Database backups (`pg_dump`) go to storage off this host.

## Commands

One binary, several subcommands:

| Command | Purpose |
|---|---|
| `wids serve` | Run the HTTP API (`--with-worker` also runs the job worker in the same process) |
| `wids worker` | Run the job worker |
| `wids migrate up\|down\|status` | Apply or roll back app migrations. `up` also applies River migrations; `down` leaves River tables in place |
| `wids user create` | Create a dashboard account: `--username U --role admin\|viewer [--password P]`, otherwise the password is read from stdin |
| `wids device create --name N` | Register a capture device. Prints its API key once; only the sha256 is stored |
| `wids healthcheck` | Probe `/api/v1/healthz` on localhost (for container health checks, no curl needed) |
| `wids mac lookup` | Find the pseudonymised form of a MAC address (admin). Not implemented yet |

## Repository layout

```
cmd/wids/            entry point and subcommands
api/openapi.yaml     API contract
internal/
  handler/           HTTP layer (implements the generated server interface)
  service/           business rules
  repository/        SQL queries and sqlc-generated code
  model/             domain types
  worker/            River jobs
  middleware/        auth, request ID, logging
  storage/           BlobStore interface and implementations (localfs now, s3 later)
  problem/           RFC 9457 error writer
  client/            optional ML service client (not created yet)
  config/
  gen/               generated code — do not edit by hand
migrations/          SQL migrations
deploy/              docker-compose, Caddyfile, .env.example, backup/restore scripts
```

Requests flow `handler → service → repository`. API, database and domain types are kept separate and converted at each boundary.

## API overview

All routes are under `/api/v1`. The contract is `api/openapi.yaml`.

| Area | Endpoints | Auth |
|---|---|---|
| Ingest | `POST /ingest/features` (features), `POST /ingest/alerts` (on-device detections), `POST /ingest/heartbeats` (the response carries pending raw-data requests), `PUT /ingest/chunks/{id}` (gzip body, `X-Content-SHA256`) | Device API key (`X-Device-Key`) |
| Auth | `POST /auth/login`, `POST /auth/logout`, `GET /auth/me` | Session cookie |
| Dashboard | `GET /overview`, `GET /alerts`, `GET /alerts/{id}`, `POST /alerts/{id}/status`, `GET /alerts/stream` (SSE), `GET /alerts/{id}/evidence`, `GET /blobs/{id}/download`, `GET /access-points`, `GET /devices`, `GET /timeseries` | Session cookie |
| Raw-data requests (later) | `POST /raw-requests`, `GET /raw-requests` | Session cookie (admin) |
| Admin | `/users`, `/settings`, `/audit-log` | Session cookie (admin) |
| System | `/healthz`, `/readyz` | — |

## Configuration

Environment variables, all with the `WIDS_` prefix (see `.env.example`):

| Variable | Default | Purpose |
|---|---|---|
| `WIDS_DATABASE_URL` | required | PostgreSQL connection string |
| `WIDS_LISTEN_ADDR` | `:8080` | HTTP listen address |
| `WIDS_PUBLIC_ORIGIN` | `https://localhost` | Browser origin(s) allowed to send mutating requests (CSRF check). Comma-separated list, e.g. `https://localhost,https://192.168.1.50` |
| `WIDS_BLOB_DIR` | `./data/blobs` | Where evidence files are stored |
| `WIDS_SESSION_TTL` | `12h` | Session lifetime (slides when more than half has passed) |
| `WIDS_COOKIE_SECURE` | `true` | `Secure` flag on the session cookie. Set `false` only for plain-HTTP development |
| `WIDS_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

## Getting started

Requires Go 1.26 (the module needs it), Docker and `make` (on Windows, work inside WSL and clone into the Linux filesystem). `sqlc` is needed only for `make gen`; `oapi-codegen` runs as a Go tool.

```bash
cp .env.example .env
make deps       # start PostgreSQL in Docker (files go to ./data/blobs by default)
make migrate    # apply migrations
make dev        # run the API (go run, no live reload)
```

Other targets: `make gen` (regenerate code from the OpenAPI spec and SQL), `make lint`, `make test`, `make up` (full stack in Docker).

## Contributing

- Branch from `dev`, open a pull request back to `dev`. `main` receives releases only, tagged `vX.Y.Z`.
- Pull request titles follow [Conventional Commits](https://www.conventionalcommits.org/). Pull requests are squash-merged.
- Change the API by editing `api/openapi.yaml` first, then run `make gen`. CI fails if generated code is out of date.
- Never edit an applied migration. Add a new one.
- Never commit `.env`, keys or captured data.

## Team

- Naran Wongvuttisaroj
- Boonyapon Boontub
