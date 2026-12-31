-- name: Usage :one
SELECT count(*) AS files, coalesce(sum(size_bytes), 0)::bigint AS bytes
FROM media_files
WHERE tenant_id = sqlc.arg(tenant_id);
