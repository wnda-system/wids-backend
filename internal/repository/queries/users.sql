-- name: CreateUser :one
INSERT INTO users (username, password_hash, role)
VALUES (@username, @password_hash, @role)
RETURNING *;

-- name: GetUserByUsername :one
SELECT * FROM users WHERE username = @username;

-- name: GetUser :one
SELECT * FROM users WHERE id = @id;

-- name: GetUserForUpdate :one
SELECT * FROM users WHERE id = @id FOR UPDATE;

-- name: ListUsers :many
SELECT * FROM users ORDER BY id;

-- name: LockActiveAdmins :many
SELECT id FROM users WHERE role = 'admin' AND NOT disabled ORDER BY id FOR UPDATE;

-- name: UpdateUser :one
UPDATE users SET
    role          = COALESCE(sqlc.narg('role')::user_role, role),
    password_hash = COALESCE(sqlc.narg('password_hash')::text, password_hash),
    disabled      = COALESCE(sqlc.narg('disabled')::boolean, disabled)
WHERE id = @id
RETURNING *;

-- name: DeleteUser :exec
DELETE FROM users WHERE id = @id;

-- name: TouchLastLogin :exec
UPDATE users SET last_login_at = now() WHERE id = @id;

-- name: CreateSession :exec
INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (@token_hash, @user_id, @expires_at);

-- name: GetSessionUser :one
SELECT u.id, u.username, u.role, s.expires_at, s.last_seen
FROM sessions s
JOIN users u ON u.id = s.user_id AND u.disabled = false
WHERE s.token_hash = @token_hash AND s.expires_at > now();

-- name: SlideSession :exec
UPDATE sessions SET last_seen = now(), expires_at = @expires_at WHERE token_hash = @token_hash;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = @token_hash;

-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = @user_id;

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions WHERE expires_at < now();

-- name: InsertAudit :exec
INSERT INTO audit_log (user_id, username, action, target, details)
VALUES (sqlc.narg('user_id')::bigint, sqlc.narg('username')::text, @action, @target, @details);

-- name: ListAudit :many
SELECT * FROM audit_log ORDER BY at DESC, id DESC LIMIT @lim OFFSET @off;

-- name: CountAudit :one
SELECT count(*) FROM audit_log;

-- name: GetSettings :one
SELECT * FROM settings WHERE id = true;

-- name: UpdateSettings :one
UPDATE settings SET
    webhook_enabled = @webhook_enabled,
    webhook_url = sqlc.narg('webhook_url')::text,
    retention_features_days = @retention_features_days,
    retention_evidence_days = @retention_evidence_days,
    offline_after_seconds = @offline_after_seconds,
    updated_at = now()
WHERE id = true
RETURNING *;
