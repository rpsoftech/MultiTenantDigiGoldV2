-- name: UpsertProviderConfig :one
-- Sets the credentials of a slot. A second call is a rotation: version goes up and the time of the change is kept.
INSERT INTO provider_configs (tenant_id, kind, provider, status, key_id, wrapped_dek, ciphertext, hint, rotated_at, updated_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(kind), sqlc.arg(provider), 'active', sqlc.arg(key_id), sqlc.arg(wrapped_dek),
        sqlc.arg(ciphertext), sqlc.arg(hint), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (tenant_id, kind) DO UPDATE SET
    provider = EXCLUDED.provider, status = 'active', key_id = EXCLUDED.key_id, wrapped_dek = EXCLUDED.wrapped_dek,
    ciphertext = EXCLUDED.ciphertext, hint = EXCLUDED.hint, version = provider_configs.version + 1,
    rotated_at = EXCLUDED.rotated_at, revoked_at = NULL, updated_at = EXCLUDED.updated_at
RETURNING id, uuid::text AS uuid, kind, provider, status, hint, version, rotated_at, revoked_at;
