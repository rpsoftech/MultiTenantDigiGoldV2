-- name: GetPlatformForLogin :one
SELECT id, uuid::text AS uuid, password_hash, platform_role::text AS platform_role, active FROM staff_users
WHERE tenant_id IS NULL AND email = sqlc.arg(email);
