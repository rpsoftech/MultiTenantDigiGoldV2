-- name: UpdateStaffMember :exec
UPDATE staff_users SET role = sqlc.arg(role)::text::staff_role_t, active = sqlc.arg(active),
       password_hash = COALESCE(sqlc.narg(password_hash), password_hash)
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(id);
