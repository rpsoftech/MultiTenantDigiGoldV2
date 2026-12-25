-- name: List :many
SELECT id, uuid, content_type, size_bytes, width, height, sha256, storage_key, created_at
FROM media_files
WHERE tenant_id = sqlc.arg(tenant_id)
ORDER BY id DESC;
