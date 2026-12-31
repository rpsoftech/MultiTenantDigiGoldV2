-- name: GetPlatformTOTP :one
SELECT key_id, wrapped_dek, ciphertext, confirmed_at, last_step FROM platform_totp
WHERE staff_id = sqlc.arg(staff_id)::bigint FOR UPDATE;
