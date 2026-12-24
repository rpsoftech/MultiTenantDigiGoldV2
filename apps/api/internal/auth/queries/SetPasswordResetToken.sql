-- name: SetPasswordResetToken :exec
UPDATE staff_password_resets SET staff_id = sqlc.arg(staff_id)::bigint, token_hash = sqlc.arg(token_hash)::text,
  password_fingerprint = sqlc.arg(password_fingerprint)::text
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(id);
