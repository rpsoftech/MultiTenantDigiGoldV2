-- name: SetWrappedKey :execrows
-- Re-wraps the data key of a slot under another master key. The ciphertext and the version do not change. Guarded by
-- the version the caller read, so a stale data key never overwrites one written by a concurrent set.
UPDATE provider_configs
SET key_id = sqlc.arg(key_id), wrapped_dek = sqlc.arg(wrapped_dek), updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND status = 'active' AND key_id = sqlc.arg(old_key_id)
  AND version = sqlc.arg(version);
