-- name: ListPlatformAdmins :many
SELECT s.uuid::text AS uuid, s.email, s.platform_role::text AS platform_role, s.active, s.created_at,
       (t.confirmed_at IS NOT NULL)::bool AS two_factor
FROM staff_users s LEFT JOIN platform_totp t ON t.staff_id = s.id
WHERE s.tenant_id IS NULL ORDER BY s.id;
