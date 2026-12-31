-- name: GetPasswordResetByToken :one
SELECT id, staff_id::bigint AS staff_id, password_fingerprint::text AS password_fingerprint FROM staff_password_resets
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND token_hash = sqlc.arg(token_hash)::text
  AND used_at IS NULL AND expires_at > sqlc.arg(now)::timestamptz
FOR UPDATE;
