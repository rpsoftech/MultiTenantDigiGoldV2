-- name: GetUnsentPasswordReset :one
SELECT id, email, host FROM staff_password_resets
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND uuid = sqlc.arg(reset_uuid)::text::uuid
  AND sent_at IS NULL AND used_at IS NULL AND expires_at > sqlc.arg(now)::timestamptz
FOR UPDATE;
