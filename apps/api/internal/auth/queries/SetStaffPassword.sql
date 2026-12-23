-- name: SetStaffPassword :exec
UPDATE staff_users SET password_hash = sqlc.arg(password_hash)
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(id);
