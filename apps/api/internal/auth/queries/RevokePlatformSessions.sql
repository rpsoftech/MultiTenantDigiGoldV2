-- name: RevokePlatformSessions :execrows
-- session_id 0 means every session of the user; keep_id names one to leave alone.
UPDATE platform_sessions SET revoked_at = sqlc.arg(now)::timestamptz, revoke_reason = sqlc.arg(reason)::text
WHERE staff_id = sqlc.arg(staff_id)::bigint AND revoked_at IS NULL
  AND (sqlc.arg(session_id)::bigint = 0 OR id = sqlc.arg(session_id)::bigint)
  AND id <> sqlc.arg(keep_id)::bigint;
