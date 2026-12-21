-- name: ListAlerts :many
SELECT a.*, d.name AS device_name,
       (SELECT count(*) FROM blobs b WHERE b.alert_id = a.id)::int AS evidence_count
FROM alerts a JOIN devices d ON d.id = a.device_id
WHERE (sqlc.narg('status')::text IS NULL OR a.status::text = sqlc.narg('status')::text)
  AND (sqlc.narg('confidence')::text IS NULL OR a.confidence::text = sqlc.narg('confidence')::text)
  AND (sqlc.narg('detector')::text IS NULL OR a.detector = sqlc.narg('detector')::text)
  AND (sqlc.narg('type')::text IS NULL OR EXISTS (SELECT 1 FROM unnest(a.types) t WHERE strpos(lower(t), lower(sqlc.narg('type')::text)) > 0))
  AND (sqlc.narg('device_id')::bigint IS NULL OR a.device_id = sqlc.narg('device_id')::bigint)
  AND (sqlc.narg('from_ts')::timestamptz IS NULL OR a.start_ts >= sqlc.narg('from_ts')::timestamptz)
  AND (sqlc.narg('to_ts')::timestamptz IS NULL OR a.start_ts < sqlc.narg('to_ts')::timestamptz)
ORDER BY a.start_ts DESC, a.id DESC
LIMIT @lim OFFSET @off;

-- name: CountAlerts :one
SELECT count(*) FROM alerts a
WHERE (sqlc.narg('status')::text IS NULL OR a.status::text = sqlc.narg('status')::text)
  AND (sqlc.narg('confidence')::text IS NULL OR a.confidence::text = sqlc.narg('confidence')::text)
  AND (sqlc.narg('detector')::text IS NULL OR a.detector = sqlc.narg('detector')::text)
  AND (sqlc.narg('type')::text IS NULL OR EXISTS (SELECT 1 FROM unnest(a.types) t WHERE strpos(lower(t), lower(sqlc.narg('type')::text)) > 0))
  AND (sqlc.narg('device_id')::bigint IS NULL OR a.device_id = sqlc.narg('device_id')::bigint)
  AND (sqlc.narg('from_ts')::timestamptz IS NULL OR a.start_ts >= sqlc.narg('from_ts')::timestamptz)
  AND (sqlc.narg('to_ts')::timestamptz IS NULL OR a.start_ts < sqlc.narg('to_ts')::timestamptz);

-- name: GetAlert :one
SELECT a.*, d.name AS device_name,
       (SELECT count(*) FROM blobs b WHERE b.alert_id = a.id)::int AS evidence_count
FROM alerts a JOIN devices d ON d.id = a.device_id
WHERE a.id = @id;

-- name: GetAlertStatusForUpdate :one
SELECT status FROM alerts WHERE id = @id FOR UPDATE;

-- name: SetAlertStatus :exec
UPDATE alerts SET status = @status, updated_at = now() WHERE id = @id;

-- name: InsertAlertAction :exec
INSERT INTO alert_actions (alert_id, user_id, username, from_status, to_status, comment)
VALUES (@alert_id, @user_id, @username, @from_status, @to_status, sqlc.narg('comment')::text);

-- name: ListAlertActions :many
SELECT * FROM alert_actions WHERE alert_id = @alert_id ORDER BY at, id;

-- name: GetAlertIDByDeviceEvent :one
SELECT id FROM alerts WHERE device_id = @device_id AND edge_event_id = @edge_event_id;

-- name: InsertSystemAlert :one
INSERT INTO alerts (device_id, edge_event_id, start_ts, end_ts, seconds, detector, types, confidence)
VALUES (@device_id, @edge_event_id, now(), now(), 1, 'system', ARRAY['Sensor offline']::text[], 'system')
ON CONFLICT (device_id, edge_event_id) DO NOTHING
RETURNING id;

-- name: ListBlobsByAlert :many
SELECT * FROM blobs WHERE alert_id = @alert_id ORDER BY start_ts NULLS LAST, id;

-- name: GetBlob :one
SELECT * FROM blobs WHERE id = @id AND kind = 'evidence';

-- name: GetBlobByAlertChunk :one
SELECT * FROM blobs WHERE alert_id = @alert_id AND chunk_id = @chunk_id;

-- name: InsertBlob :one
INSERT INTO blobs (kind, storage_key, device_id, alert_id, chunk_id, start_ts, end_ts, size, sha256, expires_at)
VALUES ('evidence', @storage_key, @device_id, @alert_id, @chunk_id, @start_ts, @end_ts, @size, @sha256, @expires_at)
ON CONFLICT (alert_id, chunk_id) DO NOTHING
RETURNING *;

-- name: ListExpiredBlobs :many
SELECT * FROM blobs WHERE expires_at IS NOT NULL AND expires_at < now() ORDER BY expires_at LIMIT 500;

-- name: DeleteBlob :exec
DELETE FROM blobs WHERE id = @id;

-- name: DeleteOldFeatures :execrows
DELETE FROM feature_windows
WHERE (device_id, ts) IN (
    SELECT f.device_id, f.ts FROM feature_windows f
    WHERE f.ts < now() - make_interval(days => @days::int)
    LIMIT 10000
);
