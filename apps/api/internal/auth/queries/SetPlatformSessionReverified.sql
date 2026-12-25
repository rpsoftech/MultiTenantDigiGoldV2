-- name: SetPlatformSessionReverified :exec
UPDATE platform_sessions SET reverified_at = sqlc.arg(now)::timestamptz WHERE id = sqlc.arg(id)::bigint;
