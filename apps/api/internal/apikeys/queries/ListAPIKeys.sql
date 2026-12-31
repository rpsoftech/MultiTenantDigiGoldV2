-- name: ListAPIKeys :many
-- Public view of the keys of a tenant, newest first: never the hash.
SELECT k.uuid::text AS uuid, k.name, k.prefix, k.scopes, k.status, k.created_at, k.revoked_at, u.last_used_at
FROM api_keys k LEFT JOIN api_key_usage u ON u.api_key_id = k.id
WHERE k.tenant_id = sqlc.arg(tenant_id)
ORDER BY k.created_at DESC, k.id DESC;
