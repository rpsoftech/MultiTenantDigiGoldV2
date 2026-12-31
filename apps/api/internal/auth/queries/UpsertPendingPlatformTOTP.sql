-- name: UpsertPendingPlatformTOTP :execrows
INSERT INTO platform_totp (staff_id, key_id, wrapped_dek, ciphertext, created_at)
VALUES (sqlc.arg(staff_id)::bigint, sqlc.arg(key_id), sqlc.arg(wrapped_dek), sqlc.arg(ciphertext), sqlc.arg(now)::timestamptz)
ON CONFLICT (staff_id) DO UPDATE
   SET key_id = EXCLUDED.key_id, wrapped_dek = EXCLUDED.wrapped_dek, ciphertext = EXCLUDED.ciphertext,
       created_at = EXCLUDED.created_at, last_step = 0
 WHERE platform_totp.confirmed_at IS NULL;
