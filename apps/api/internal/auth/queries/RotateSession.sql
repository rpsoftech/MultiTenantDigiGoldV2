-- name: RotateSession :exec
UPDATE auth_sessions
SET access_hash = sqlc.arg(access_hash), access_expires_at = sqlc.arg(access_expires_at),
    refresh_hash = sqlc.arg(refresh_hash), prev_refresh_hash = sqlc.arg(prev_refresh_hash),
    refresh_expires_at = sqlc.arg(refresh_expires_at), last_used_at = sqlc.arg(last_used_at)
WHERE id = sqlc.arg(id);
