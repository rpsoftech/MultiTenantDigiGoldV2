-- name: OwnerRevokeSession :one
UPDATE auth_sessions SET revoked_at = COALESCE(revoked_at, $3), revoke_reason = COALESCE(revoke_reason, 'owner_revoked')
WHERE tenant_id = $1 AND uuid = $2::uuid RETURNING id;
