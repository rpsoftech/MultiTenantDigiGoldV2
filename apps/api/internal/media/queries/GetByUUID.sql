-- name: GetByUUID :one
SELECT content_type, storage_key
FROM media_files
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)::uuid;
