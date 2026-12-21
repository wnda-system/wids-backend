-- name: ListCaptures :many
SELECT c.*, d.name AS device_name, b.size AS file_size
FROM captures c JOIN devices d ON d.id = c.device_id LEFT JOIN blobs b ON b.id = c.blob_id
ORDER BY c.created_at DESC, c.id DESC LIMIT 50;

-- name: GetCapture :one
SELECT c.*, d.name AS device_name, b.size AS file_size
FROM captures c JOIN devices d ON d.id = c.device_id LEFT JOIN blobs b ON b.id = c.blob_id
WHERE c.id = @id;

-- name: GetOpenCaptureID :one
SELECT id FROM captures WHERE device_id = @device_id AND state IN ('queued', 'starting', 'capturing', 'saving');

-- name: ListCaptureMarks :many
SELECT * FROM capture_marks WHERE capture_id = ANY(@capture_ids::bigint[]) ORDER BY start_ts, id;

-- name: CreateCapture :one
INSERT INTO captures (device_id, profile, experiment, channel, width, duration_s, max_packets, created_by, username)
VALUES (@device_id, @profile, @experiment, @channel, @width, @duration_s, @max_packets, @created_by, @username)
RETURNING id;

-- name: StopCapture :execrows
UPDATE captures SET stop_requested = true,
    state = CASE WHEN state = 'queued' THEN 'cancelled' ELSE state END,
    finished_at = CASE WHEN state = 'queued' THEN now() ELSE finished_at END
WHERE id = @id AND state IN ('queued', 'starting', 'capturing');

-- A capture only moves forward: queued -> starting -> capturing -> saving -> done, or failed.
-- The row lock makes 'starting' a claim that a cancel can no longer undo.
-- name: ReportCapture :execrows
UPDATE captures SET
    state = @state, reported_at = now(),
    packets = COALESCE(sqlc.narg('packets')::bigint, packets),
    filename = COALESCE(sqlc.narg('filename')::text, filename),
    message = COALESCE(sqlc.narg('message')::text, message),
    detection_resumed = COALESCE(sqlc.narg('detection_resumed')::boolean, detection_resumed),
    ground_truth_csv = COALESCE(sqlc.narg('ground_truth_csv')::text, ground_truth_csv),
    started_at = CASE WHEN @state = 'capturing' THEN COALESCE(started_at, now()) ELSE started_at END,
    finished_at = CASE WHEN @state IN ('saving', 'done', 'failed') THEN COALESCE(finished_at, now()) ELSE finished_at END
WHERE id = @id AND device_id = @device_id AND (
       (state = 'queued' AND @state = 'starting')
    OR (state = 'starting' AND @state IN ('capturing', 'failed'))
    OR (state = 'capturing' AND @state IN ('capturing', 'saving', 'failed'))
    OR (state = 'saving' AND @state IN ('saving', 'done', 'failed'))
    OR (state IN ('done', 'failed') AND @state = state));

-- name: ExpireCaptures :execrows
UPDATE captures SET state = 'failed', finished_at = COALESCE(finished_at, now()),
    message = CASE WHEN state = 'queued' THEN 'The sensor did not pick this up.' ELSE 'Lost contact with the sensor during the capture.' END
WHERE (state = 'queued' AND created_at < now() - interval '2 minutes')
   OR (state IN ('starting', 'capturing', 'saving') AND reported_at < now() - interval '30 minutes');

-- name: EndRunningMark :execrows
UPDATE capture_marks SET end_ts = now() WHERE capture_id = @capture_id AND end_ts IS NULL;

-- name: InsertCaptureMark :execrows
INSERT INTO capture_marks (capture_id, attack, pmf, notes, username)
SELECT c.id, @attack, @pmf, @notes, @username FROM captures c
WHERE c.id = @capture_id AND c.profile = 'field' AND c.state = 'capturing';

-- name: DeleteCaptureMark :execrows
DELETE FROM capture_marks m USING captures c
WHERE m.id = @id AND m.capture_id = @capture_id AND c.id = m.capture_id AND c.state = 'capturing';

-- name: InsertCaptureBlob :one
INSERT INTO blobs (kind, storage_key, device_id, size, sha256, expires_at)
VALUES ('capture', @storage_key, @device_id, @size, @sha256, @expires_at) RETURNING id;

-- name: SetCaptureBlob :execrows
UPDATE captures SET blob_id = @blob_id, reported_at = now()
WHERE id = @id AND device_id = @device_id AND state = 'saving' AND blob_id IS NULL;

-- name: GetCaptureBlob :one
SELECT b.storage_key, b.size, c.filename FROM captures c JOIN blobs b ON b.id = c.blob_id WHERE c.id = @id;
