-- name: SetPlatformPassword :exec
UPDATE staff_users SET password_hash = sqlc.arg(password_hash), reset_pending = false
WHERE tenant_id IS NULL AND id = sqlc.arg(id)::bigint;
