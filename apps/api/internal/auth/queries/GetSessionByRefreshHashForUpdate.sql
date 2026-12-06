-- name: GetSessionByRefreshHashForUpdate :one
SELECT id, uuid::text, subject_type, staff_id, customer_id, refresh_expires_at, revoked_at, refresh_hash
 FROM auth_sessions
WHERE tenant_id = $1 AND (refresh_hash = $2 OR prev_refresh_hash = $2) FOR UPDATE;
