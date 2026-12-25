-- name: UpsertPendingTOTP :execrows
-- A pending secret may be replaced; a confirmed one never is (the WHERE makes that update touch no row).
INSERT INTO staff_totp (tenant_id, staff_id, key_id, wrapped_dek, ciphertext, created_at)
VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(staff_id)::bigint, sqlc.arg(key_id), sqlc.arg(wrapped_dek),
        sqlc.arg(ciphertext), sqlc.arg(now)::timestamptz)
ON CONFLICT (tenant_id, staff_id) DO UPDATE
   SET key_id = EXCLUDED.key_id, wrapped_dek = EXCLUDED.wrapped_dek, ciphertext = EXCLUDED.ciphertext,
       created_at = EXCLUDED.created_at, last_step = 0
 WHERE staff_totp.confirmed_at IS NULL;
