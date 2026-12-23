-- name: GetStaffForLogin :one
-- FOR SHARE makes a sign in and a password change of the same account take turns, so no session can be opened with
-- a password that was replaced while it was being checked.
SELECT id, uuid::text AS uuid, password_hash, role::text AS role, active FROM staff_users
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND email = sqlc.arg(email) AND role IS NOT NULL
FOR SHARE;
