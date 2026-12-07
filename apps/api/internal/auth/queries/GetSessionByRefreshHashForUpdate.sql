-- name: GetSessionByRefreshHashForUpdate :one
SELECT id, uuid::text AS uuid, subject_type, staff_id, customer_id, refresh_expires_at, revoked_at, refresh_hash,
       last_used_at
FROM auth_sessions
WHERE tenant_id = sqlc.arg(tenant_id)
  AND (refresh_hash = sqlc.arg(refresh_hash) OR prev_refresh_hash = sqlc.arg(refresh_hash)) FOR UPDATE;
