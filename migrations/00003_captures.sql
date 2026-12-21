-- +goose Up
-- +goose StatementBegin
ALTER TABLE blobs DROP CONSTRAINT blobs_kind_check;
ALTER TABLE blobs ADD CONSTRAINT blobs_kind_check CHECK (kind IN ('evidence', 'capture'));

CREATE TABLE captures (
    id                bigserial PRIMARY KEY,
    device_id         bigint NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    profile           text NOT NULL CHECK (profile IN ('quick', 'field')),
    experiment        text NOT NULL DEFAULT '',
    channel           integer NOT NULL,
    width             text NOT NULL CHECK (width IN ('HT20', 'HT40+', 'HT40-', '80MHz')),
    duration_s        integer NOT NULL CHECK (duration_s BETWEEN 5 AND 86400),
    max_packets       integer,
    state             text NOT NULL DEFAULT 'queued'
                      CHECK (state IN ('queued', 'starting', 'capturing', 'saving', 'done', 'failed', 'cancelled')),
    stop_requested    boolean NOT NULL DEFAULT false,
    packets           bigint NOT NULL DEFAULT 0,
    filename          text,
    message           text,
    detection_resumed boolean,
    ground_truth_csv  text,
    blob_id           bigint REFERENCES blobs(id) ON DELETE SET NULL,
    created_by        bigint REFERENCES users(id) ON DELETE SET NULL,
    username          text NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    reported_at       timestamptz,
    started_at        timestamptz,
    finished_at       timestamptz
);
CREATE INDEX captures_recent_idx ON captures(created_at DESC);
-- A sensor has one adapter, so it does one capture at a time.
CREATE UNIQUE INDEX captures_open_idx ON captures(device_id)
    WHERE state IN ('queued', 'starting', 'capturing', 'saving');

CREATE TABLE capture_marks (
    id          bigserial PRIMARY KEY,
    capture_id  bigint NOT NULL REFERENCES captures(id) ON DELETE CASCADE,
    start_ts    timestamptz NOT NULL DEFAULT now(),
    end_ts      timestamptz,
    attack      text NOT NULL,
    pmf         text NOT NULL CHECK (pmf IN ('on', 'off', 'unknown')),
    notes       text NOT NULL DEFAULT '',
    username    text NOT NULL,
    CHECK (end_ts IS NULL OR end_ts >= start_ts)
);
CREATE INDEX capture_marks_capture_idx ON capture_marks(capture_id);
-- At most one running attack per capture.
CREATE UNIQUE INDEX capture_marks_running_idx ON capture_marks(capture_id) WHERE end_ts IS NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS capture_marks, captures;
DELETE FROM blobs WHERE kind = 'capture';
ALTER TABLE blobs DROP CONSTRAINT blobs_kind_check;
ALTER TABLE blobs ADD CONSTRAINT blobs_kind_check CHECK (kind IN ('evidence'));
-- +goose StatementEnd
