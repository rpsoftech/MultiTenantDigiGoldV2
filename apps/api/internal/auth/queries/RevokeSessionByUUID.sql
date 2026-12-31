-- name: RevokeSessionByUUID :execrows
UPDATE auth_sessions SET revoked_at = sqlc.arg(now)::timestamptz, revoke_reason = sqlc.arg(reason)::text
WHERE tenant_id = sqlc.arg(tenant_id) AND revoked_at IS NULL AND uuid = sqlc.arg(session_uuid)::uuid;
