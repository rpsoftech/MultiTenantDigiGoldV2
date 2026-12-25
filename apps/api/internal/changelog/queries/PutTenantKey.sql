-- name: PutTenantKey :one
-- Stores a tenant's sealed archive key unless one exists, and returns the stored one.
SELECT key_id::text, wrapped_dek::bytea, ciphertext::bytea
FROM changelog.put_tenant_key(sqlc.arg(tenant_id)::bigint, sqlc.arg(key_id)::text, sqlc.arg(wrapped_dek)::bytea,
                              sqlc.arg(ciphertext)::bytea);
