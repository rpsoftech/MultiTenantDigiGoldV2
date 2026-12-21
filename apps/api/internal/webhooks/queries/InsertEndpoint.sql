-- name: InsertEndpoint :one
INSERT INTO webhook_endpoints (uuid, tenant_id, url, description, event_types, key_id, wrapped_dek, ciphertext, signing_hint,
                               rotated_at, created_at, updated_at, created_by)
VALUES (sqlc.arg(uuid)::uuid, sqlc.arg(tenant_id), sqlc.arg(url), sqlc.arg(description), sqlc.arg(event_types)::text[], sqlc.arg(key_id),
        sqlc.arg(wrapped_dek), sqlc.arg(ciphertext), sqlc.arg(signing_hint), sqlc.arg(now), sqlc.arg(now), sqlc.arg(now),
        sqlc.narg(created_by))
RETURNING id, uuid::text AS uuid, url, description, event_types, status, signing_hint, signing_version, rotated_at, created_at;
