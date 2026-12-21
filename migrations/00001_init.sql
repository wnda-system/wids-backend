-- +goose Up
-- +goose StatementBegin

CREATE TYPE user_role AS ENUM ('admin', 'viewer');
CREATE TYPE alert_status AS ENUM ('open', 'acknowledged', 'resolved', 'false_positive');
CREATE TYPE alert_confidence AS ENUM ('rule', 'info', 'low', 'normal', 'system');
CREATE TYPE ap_classification AS ENUM ('unknown', 'authorized', 'neighbor', 'suspected_rogue');

CREATE TABLE users (
    id             bigserial PRIMARY KEY,
    username       text NOT NULL UNIQUE,
    password_hash  text NOT NULL,              -- argon2id, PHC string format
    role           user_role NOT NULL,
    disabled       boolean NOT NULL DEFAULT false,
    created_at     timestamptz NOT NULL DEFAULT now(),
    last_login_at  timestamptz
);

CREATE TABLE sessions (
    token_hash  bytea PRIMARY KEY,              -- sha256 of the cookie value
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    last_seen   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sessions_user_idx ON sessions(user_id);
CREATE INDEX sessions_expires_idx ON sessions(expires_at);

CREATE TABLE devices (
    id              bigserial PRIMARY KEY,
    name            text NOT NULL UNIQUE,
    key_hash        bytea NOT NULL UNIQUE,      -- sha256 of the API key
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_seen       timestamptz,
    last_heartbeat  jsonb,                      -- without access_points
    offline_alerted boolean NOT NULL DEFAULT false,
    disabled_at     timestamptz                 -- revoked key
);

-- One row per device per second (about 2.6M rows/month per sensor). A plain
-- table is enough at this scale; the worker deletes old rows in daily batches.
CREATE TABLE feature_windows (
    device_id        bigint NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    ts               timestamptz NOT NULL,
    feature_version  int NOT NULL,
    features         jsonb NOT NULL,
    a_score          double precision,
    a_alert          boolean NOT NULL DEFAULT false,
    b_alert          boolean NOT NULL DEFAULT false,
    PRIMARY KEY (device_id, ts)
);
CREATE INDEX feature_windows_ts_idx ON feature_windows(ts);

CREATE TABLE alerts (
    id             bigserial PRIMARY KEY,
    device_id      bigint NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    edge_event_id  text NOT NULL,
    start_ts       timestamptz NOT NULL,
    end_ts         timestamptz NOT NULL,
    seconds        int NOT NULL,
    detector       text NOT NULL CHECK (detector IN ('A', 'B', 'A+B', 'system')),
    types          text[] NOT NULL DEFAULT '{}',
    confidence     alert_confidence NOT NULL,
    peak_score     double precision,
    features       jsonb NOT NULL DEFAULT '{}',
    details        jsonb NOT NULL DEFAULT '{}',
    explain        text[] NOT NULL DEFAULT '{}',
    status         alert_status NOT NULL DEFAULT 'open',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (device_id, edge_event_id)
);
CREATE INDEX alerts_start_idx ON alerts(start_ts DESC);
CREATE INDEX alerts_status_idx ON alerts(status, start_ts DESC);
CREATE INDEX alerts_types_idx ON alerts USING gin(types);

CREATE TABLE alert_actions (
    id           bigserial PRIMARY KEY,
    alert_id     bigint NOT NULL REFERENCES alerts(id) ON DELETE CASCADE,
    user_id      bigint REFERENCES users(id) ON DELETE SET NULL,
    username     text NOT NULL,                 -- kept if the user is deleted
    from_status  alert_status NOT NULL,
    to_status    alert_status NOT NULL,
    comment      text,
    at           timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX alert_actions_alert_idx ON alert_actions(alert_id, at);

CREATE TABLE access_points (
    bssid           text PRIMARY KEY,
    ssid            text,
    channel         int,
    signal_dbm      double precision,
    classification  ap_classification NOT NULL DEFAULT 'unknown',
    note            text,
    first_seen      timestamptz NOT NULL,
    last_seen       timestamptz NOT NULL,
    last_device_id  bigint REFERENCES devices(id) ON DELETE SET NULL
);
CREATE INDEX access_points_last_seen_idx ON access_points(last_seen DESC);

CREATE TABLE blobs (
    id          bigserial PRIMARY KEY,
    kind        text NOT NULL CHECK (kind IN ('evidence')),
    storage_key text NOT NULL UNIQUE,
    device_id   bigint NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    alert_id    bigint REFERENCES alerts(id) ON DELETE SET NULL,
    chunk_id    text,
    start_ts    timestamptz,
    end_ts      timestamptz,
    size        bigint NOT NULL,
    sha256      text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz,
    UNIQUE (alert_id, chunk_id)
);
CREATE INDEX blobs_expires_idx ON blobs(expires_at) WHERE expires_at IS NOT NULL;

-- Single-row settings table.
CREATE TABLE settings (
    id                       boolean PRIMARY KEY DEFAULT true CHECK (id),
    webhook_enabled          boolean NOT NULL DEFAULT false,
    webhook_url              text,
    retention_features_days  int NOT NULL DEFAULT 30,
    retention_evidence_days  int NOT NULL DEFAULT 90,
    offline_after_seconds    int NOT NULL DEFAULT 180,
    updated_at               timestamptz NOT NULL DEFAULT now()
);
INSERT INTO settings DEFAULT VALUES;

CREATE TABLE audit_log (
    id        bigserial PRIMARY KEY,
    at        timestamptz NOT NULL DEFAULT now(),
    user_id   bigint REFERENCES users(id) ON DELETE SET NULL,
    username  text,
    action    text NOT NULL,
    target    text NOT NULL,
    details   jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX audit_log_at_idx ON audit_log(at DESC);

-- Notify the SSE hub whenever an alert is created or changes. Only the id
-- travels in the payload; listeners load the row.
CREATE FUNCTION notify_alert_change() RETURNS trigger AS $$
BEGIN
    PERFORM pg_notify('alert_changed', NEW.id::text);
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER alerts_notify
    AFTER INSERT OR UPDATE OF end_ts, seconds, types, peak_score, status ON alerts
    FOR EACH ROW EXECUTE FUNCTION notify_alert_change();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS audit_log, settings, blobs, access_points, alert_actions, alerts,
    feature_windows, devices, sessions, users CASCADE;
DROP FUNCTION IF EXISTS notify_alert_change();
DROP TYPE IF EXISTS ap_classification, alert_confidence, alert_status, user_role;
-- +goose StatementEnd
