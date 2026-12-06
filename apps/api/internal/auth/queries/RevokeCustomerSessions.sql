-- name: RevokeCustomerSessions :exec
UPDATE auth_sessions SET revoked_at = $3, revoke_reason = $4
WHERE tenant_id = $1 AND revoked_at IS NULL AND customer_id = $2::bigint;
