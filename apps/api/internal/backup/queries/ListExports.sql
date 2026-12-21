-- name: ListExports :many
SELECT * FROM tenant_exports WHERE tenant_id = sqlc.arg(tenant_id) ORDER BY id DESC LIMIT sqlc.arg(max_rows);
