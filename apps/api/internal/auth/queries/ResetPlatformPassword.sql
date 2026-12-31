-- name: ResetPlatformPassword :one
-- A password somebody else chose: the account has to replace it.
UPDATE staff_users SET password_hash = sqlc.arg(password_hash), reset_pending = true
WHERE tenant_id IS NULL AND uuid = sqlc.arg(admin_uuid)::uuid RETURNING id;
