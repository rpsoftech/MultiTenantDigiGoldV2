-- name: GetStaffTOTP :one
SELECT key_id, wrapped_dek, ciphertext, confirmed_at, last_step FROM staff_totp
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND staff_id = sqlc.arg(staff_id)::bigint
FOR UPDATE;
