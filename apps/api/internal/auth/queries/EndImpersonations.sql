-- name: EndImpersonations :many
-- Ends the open sessions that match. Zero and empty filters match everything; keep_session_id leaves those of one
-- platform session alone; only_expired limits to lapsed ones,
-- whose end time is the time they stopped working.
UPDATE impersonation_sessions
SET ended_at = LEAST(expires_at, sqlc.arg(now)::timestamptz), end_reason = sqlc.arg(reason)::text
WHERE ended_at IS NULL
  AND (sqlc.arg(staff_id)::bigint = 0 OR staff_id = sqlc.arg(staff_id)::bigint)
  AND (sqlc.arg(platform_session_id)::bigint = 0 OR platform_session_id = sqlc.arg(platform_session_id)::bigint)
  AND (sqlc.arg(session_uuid)::text = '' OR uuid::text = sqlc.arg(session_uuid)::text)
  AND platform_session_id <> sqlc.arg(keep_session_id)::bigint
  AND (NOT sqlc.arg(only_expired)::bool OR expires_at <= sqlc.arg(now)::timestamptz)
RETURNING id, uuid::text AS uuid, tenant_id, staff_id, end_reason::text AS end_reason;
