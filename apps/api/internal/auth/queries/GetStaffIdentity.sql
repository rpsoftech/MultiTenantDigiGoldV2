-- name: GetStaffIdentity :one
SELECT uuid::text AS uuid, email, role::text AS role, active FROM staff_users
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(id)::bigint AND role IS NOT NULL;
