-- +goose Up
-- +goose StatementBegin

-- Latest model/sensor status per device (POST /ingest/status).
CREATE TABLE device_status (
    device_id    bigint PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    sent_at      timestamptz NOT NULL,
    received_at  timestamptz NOT NULL DEFAULT now(),
    status       jsonb NOT NULL
);

-- Latest training-data info per device (POST /ingest/training).
CREATE TABLE device_training (
    device_id    bigint PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    computed_at  timestamptz NOT NULL,
    received_at  timestamptz NOT NULL DEFAULT now(),
    info         jsonb NOT NULL
);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS device_training, device_status;
-- +goose StatementEnd
