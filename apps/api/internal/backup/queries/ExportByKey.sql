-- name: ExportByKey :one
SELECT * FROM tenant_exports WHERE tenant_id = sqlc.arg(tenant_id) AND idempotency_key = sqlc.arg(idempotency_key);
