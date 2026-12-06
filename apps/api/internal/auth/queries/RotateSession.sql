-- name: RotateSession :exec
UPDATE auth_sessions SET access_hash = $2, access_expires_at = $3, refresh_hash = $4, prev_refresh_hash = $5,
refresh_expires_at = $6, last_used_at = $7 WHERE id = $1;
