-- name: GetKeyByPrefix :one
SELECT id, uuid::text AS uuid, tenant_id, key_hash, scopes, status
FROM api_keys
WHERE prefix = sqlc.arg(prefix);
