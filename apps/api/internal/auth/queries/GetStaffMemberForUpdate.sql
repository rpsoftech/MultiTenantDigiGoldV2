-- name: GetStaffMemberForUpdate :one
SELECT s.id, s.uuid::text AS uuid, s.email, s.role::text AS role, s.active, s.created_at,
       EXISTS (SELECT 1 FROM staff_totp t WHERE t.tenant_id = s.tenant_id AND t.staff_id = s.id
               AND t.confirmed_at IS NOT NULL) AS two_factor
FROM staff_users s
WHERE s.tenant_id = sqlc.arg(tenant_id)::bigint AND s.uuid = sqlc.arg(staff_uuid)::uuid AND s.role IS NOT NULL
FOR UPDATE OF s;
