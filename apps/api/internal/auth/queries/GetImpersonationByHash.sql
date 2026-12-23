-- name: GetImpersonationByHash :one
-- The account and the platform session behind it are checked on every request.
SELECT i.id, i.uuid::text AS uuid, i.expires_at, i.ended_at, s.id AS staff_id, s.uuid::text AS staff_uuid,
       s.platform_role::text AS platform_role, s.active, p.revoked_at AS session_revoked_at
FROM impersonation_sessions i
JOIN staff_users s ON s.id = i.staff_id AND s.tenant_id IS NULL
JOIN platform_sessions p ON p.id = i.platform_session_id
WHERE i.tenant_id = sqlc.arg(tenant_id)::bigint AND i.access_hash = sqlc.arg(access_hash);
