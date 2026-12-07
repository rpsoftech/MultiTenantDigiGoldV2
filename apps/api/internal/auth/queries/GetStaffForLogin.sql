-- name: GetStaffForLogin :one
SELECT id, uuid::text AS uuid, password_hash, role::text AS role, active FROM staff_users
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND email = sqlc.arg(email) AND role IS NOT NULL;
