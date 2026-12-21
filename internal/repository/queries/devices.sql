-- name: CreateDevice :one
INSERT INTO devices (name, key_hash) VALUES (@name, @key_hash) RETURNING *;

-- name: GetActiveDeviceByKeyHash :one
SELECT * FROM devices WHERE key_hash = @key_hash AND disabled_at IS NULL;

-- name: TouchDevice :exec
UPDATE devices SET last_seen = now() WHERE id = @id;

-- name: ListDevices :many
SELECT d.*, s.offline_after_seconds,
       (d.last_seen IS NOT NULL AND d.last_seen > now() - make_interval(secs => s.offline_after_seconds::float8))::boolean AS online
FROM devices d CROSS JOIN settings s
ORDER BY d.id;

-- name: GetDevice :one
SELECT d.*, s.offline_after_seconds,
       (d.last_seen IS NOT NULL AND d.last_seen > now() - make_interval(secs => s.offline_after_seconds::float8))::boolean AS online
FROM devices d CROSS JOIN settings s
WHERE d.id = @id;

-- name: SetHeartbeat :exec
UPDATE devices SET last_heartbeat = @last_heartbeat, last_seen = now(), offline_alerted = false WHERE id = @id;

-- name: ListOfflineDevices :many
SELECT d.id FROM devices d CROSS JOIN settings s
WHERE d.disabled_at IS NULL AND d.offline_alerted = false AND d.last_seen IS NOT NULL
  AND d.last_seen < now() - make_interval(secs => s.offline_after_seconds::float8);

-- name: MarkOfflineAlerted :exec
UPDATE devices SET offline_alerted = true WHERE id = @id;

-- name: ListAccessPoints :many
SELECT * FROM access_points
WHERE (sqlc.narg('classification')::text IS NULL OR classification::text = sqlc.narg('classification')::text)
  AND (sqlc.narg('q')::text IS NULL OR bssid ILIKE '%' || sqlc.narg('q')::text || '%' OR ssid ILIKE '%' || sqlc.narg('q')::text || '%')
ORDER BY last_seen DESC
LIMIT 1000;

-- name: UpdateAccessPoint :one
UPDATE access_points SET
    classification = COALESCE(sqlc.narg('classification')::ap_classification, classification),
    note = CASE WHEN @set_note::boolean THEN sqlc.narg('note')::text ELSE note END
WHERE bssid = @bssid
RETURNING *;
