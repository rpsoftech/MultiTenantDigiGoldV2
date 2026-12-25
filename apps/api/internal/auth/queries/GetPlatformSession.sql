-- name: GetPlatformSession :one
-- The account is read with the session, so a deactivated or demoted user loses access at once.
SELECT p.id, p.uuid::text AS uuid, p.expires_at, p.reverified_at, p.revoked_at, s.id AS staff_id,
       s.uuid::text AS staff_uuid, s.email, s.platform_role::text AS platform_role, s.active, s.reset_pending
FROM platform_sessions p JOIN staff_users s ON s.id = p.staff_id AND s.tenant_id IS NULL
WHERE p.access_hash = sqlc.arg(access_hash);
