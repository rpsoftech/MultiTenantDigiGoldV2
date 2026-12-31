-- name: RevokeOtherStaffSessions :execrows
UPDATE auth_sessions SET revoked_at = sqlc.arg(now)::timestamptz, revoke_reason = 'password_changed'
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND revoked_at IS NULL AND staff_id = sqlc.arg(staff_id)::bigint
  AND uuid <> sqlc.arg(keep_session_uuid)::text::uuid;
