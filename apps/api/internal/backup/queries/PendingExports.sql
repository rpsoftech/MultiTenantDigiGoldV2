-- name: PendingExports :many
SELECT * FROM tenant_exports WHERE tenant_id = sqlc.arg(tenant_id) AND status = 'pending' ORDER BY id LIMIT sqlc.arg(max_rows);
