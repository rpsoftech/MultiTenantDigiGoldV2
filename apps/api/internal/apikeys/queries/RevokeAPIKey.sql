-- name: RevokeAPIKey :one
UPDATE api_keys SET status = 'revoked', revoked_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)::uuid AND status = 'active'
RETURNING id, uuid::text AS uuid, name, prefix, scopes, status, created_at, revoked_at;
