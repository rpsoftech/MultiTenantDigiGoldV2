-- name: GetSessionByAccessHash :one
SELECT uuid::text AS uuid, subject_type, staff_id, customer_id, access_expires_at, revoked_at
FROM auth_sessions WHERE tenant_id = sqlc.arg(tenant_id) AND access_hash = sqlc.arg(access_hash);
