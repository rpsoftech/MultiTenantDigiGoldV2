-- name: CompleteExport :one
-- Only a pending export completes, so a second worker that did the same work changes nothing.
UPDATE tenant_exports
SET status = 'completed', object_key = sqlc.arg(object_key), size_bytes = sqlc.arg(size_bytes), sha256 = sqlc.arg(sha256),
    table_rows = sqlc.arg(table_rows), completed_at = sqlc.arg(completed_at)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND status = 'pending'
RETURNING *;
