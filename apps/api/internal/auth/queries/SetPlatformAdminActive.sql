-- name: SetPlatformAdminActive :one
UPDATE staff_users SET active = sqlc.arg(active)
WHERE tenant_id IS NULL AND uuid = sqlc.arg(admin_uuid)::uuid RETURNING id, platform_role::text AS platform_role;
