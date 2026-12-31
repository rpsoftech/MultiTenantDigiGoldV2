-- name: OwnerRevokeSession :one
UPDATE auth_sessions
SET revoked_at = COALESCE(revoked_at, sqlc.arg(now)::timestamptz), revoke_reason = COALESCE(revoke_reason, 'owner_revoked')
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(session_uuid)::uuid RETURNING id;
