-- name: TenantKey :one
-- A tenant's sealed archive key.
SELECT key_id::text, wrapped_dek::bytea, ciphertext::bytea FROM changelog.tenant_key(sqlc.arg(tenant_id)::bigint);
