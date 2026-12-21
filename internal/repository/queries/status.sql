-- Out-of-order or repeated reports never replace a newer one.

-- name: UpsertDeviceStatus :exec
INSERT INTO device_status (device_id, sent_at, status) VALUES (@device_id, @sent_at, @status)
ON CONFLICT (device_id) DO UPDATE SET
    sent_at = EXCLUDED.sent_at, received_at = now(), status = EXCLUDED.status
WHERE device_status.sent_at <= EXCLUDED.sent_at;

-- name: GetDeviceStatus :one
SELECT status FROM device_status WHERE device_id = @device_id;

-- name: UpsertDeviceTraining :exec
INSERT INTO device_training (device_id, computed_at, info) VALUES (@device_id, @computed_at, @info)
ON CONFLICT (device_id) DO UPDATE SET
    computed_at = EXCLUDED.computed_at, received_at = now(), info = EXCLUDED.info
WHERE device_training.computed_at <= EXCLUDED.computed_at;

-- name: GetDeviceTraining :one
SELECT info FROM device_training WHERE device_id = @device_id;
