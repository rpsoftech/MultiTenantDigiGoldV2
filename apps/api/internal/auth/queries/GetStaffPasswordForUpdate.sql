-- name: GetStaffPasswordForUpdate :one
SELECT password_hash FROM staff_users
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(id) AND active AND role IS NOT NULL
FOR NO KEY UPDATE;
