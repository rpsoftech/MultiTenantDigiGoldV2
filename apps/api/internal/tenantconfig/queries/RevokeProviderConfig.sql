-- name: RevokeProviderConfig :one
-- Destroys the sealed credentials of a slot and keeps the row, so the slot shows as revoked.
UPDATE provider_configs
SET status = 'revoked', key_id = NULL, wrapped_dek = NULL, ciphertext = NULL, hint = '',
    revoked_at = sqlc.arg(now), updated_at = sqlc.arg(now), version = version + 1
WHERE tenant_id = sqlc.arg(tenant_id) AND kind = sqlc.arg(kind) AND status = 'active'
RETURNING id, uuid::text AS uuid, kind, provider, status, hint, version, rotated_at, revoked_at;
