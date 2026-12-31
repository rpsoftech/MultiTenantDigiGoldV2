-- name: ListStaff :many
SELECT s.uuid::text AS uuid, s.email, s.role::text AS role, s.active, s.created_at,
       (t.confirmed_at IS NOT NULL)::boolean AS two_factor
FROM staff_users s
LEFT JOIN staff_totp t ON t.tenant_id = s.tenant_id AND t.staff_id = s.id
WHERE s.tenant_id = sqlc.arg(tenant_id)::bigint AND s.role IS NOT NULL
ORDER BY s.created_at, s.id;
