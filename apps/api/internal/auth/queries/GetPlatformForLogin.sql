-- name: GetPlatformForLogin :one
-- The row is held until the sign in step commits: one that races a password change waits and reads the new password.
SELECT id, uuid::text AS uuid, password_hash, platform_role::text AS platform_role, active FROM staff_users
WHERE tenant_id IS NULL AND email = sqlc.arg(email) FOR SHARE;
