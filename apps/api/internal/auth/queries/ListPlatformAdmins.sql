-- name: ListPlatformAdmins :many
-- One page in order of creation. after_uuid empty starts at the first; one that names no account gives an empty page.
SELECT s.uuid::text AS uuid, s.email, s.platform_role::text AS platform_role, s.active, s.created_at,
       (t.confirmed_at IS NOT NULL)::bool AS two_factor
FROM staff_users s LEFT JOIN platform_totp t ON t.staff_id = s.id
WHERE s.tenant_id IS NULL
  AND (sqlc.arg(after_uuid)::text = ''
       OR s.id > (SELECT a.id FROM staff_users a WHERE a.uuid::text = sqlc.arg(after_uuid)::text AND a.tenant_id IS NULL))
ORDER BY s.id
LIMIT sqlc.arg(max_rows)::int;
