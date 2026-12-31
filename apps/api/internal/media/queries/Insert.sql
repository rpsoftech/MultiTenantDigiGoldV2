-- name: Insert :one
INSERT INTO media_files (tenant_id, content_type, size_bytes, width, height, sha256, storage_key, uploaded_by)
VALUES (sqlc.arg(tenant_id), sqlc.arg(content_type), sqlc.arg(size_bytes), sqlc.arg(width), sqlc.arg(height),
        sqlc.arg(sha256), sqlc.arg(storage_key), sqlc.arg(uploaded_by))
RETURNING id, uuid, created_at;
