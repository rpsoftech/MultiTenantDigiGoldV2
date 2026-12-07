-- name: GetStaffForLogin :one
SELECT id, uuid::text, password_hash, role::text, active FROM staff_users
WHERE tenant_id = $1 AND email = $2 AND role IS NOT NULL;
