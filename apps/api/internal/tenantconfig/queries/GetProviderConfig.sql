-- name: GetProviderConfig :one
-- The sealed credentials of one slot, for the resolver. Never selected by an API handler.
SELECT id, kind, provider, status, key_id, wrapped_dek, ciphertext, version
FROM provider_configs
WHERE tenant_id = sqlc.arg(tenant_id) AND kind = sqlc.arg(kind);
