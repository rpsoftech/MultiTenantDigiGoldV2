-- name: InsertAPIKey :one
INSERT INTO api_keys (tenant_id, name, prefix, key_hash, scopes, created_by, created_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(name), sqlc.arg(prefix), sqlc.arg(key_hash), sqlc.arg(scopes)::text[],
        sqlc.narg(created_by), sqlc.arg(now))
RETURNING id, uuid::text AS uuid, name, prefix, scopes, status, created_at;
