-- name: GetSessionByAccessHash :one
SELECT uuid::text, subject_type, staff_id, customer_id, access_expires_at, revoked_at
FROM auth_sessions WHERE tenant_id = $1 AND access_hash = $2;
