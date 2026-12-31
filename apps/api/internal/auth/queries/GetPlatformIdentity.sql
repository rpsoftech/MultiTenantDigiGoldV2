-- name: GetPlatformIdentity :one
SELECT uuid::text AS uuid, email, platform_role::text AS platform_role, active, reset_pending FROM staff_users
WHERE tenant_id IS NULL AND id = sqlc.arg(id)::bigint;
