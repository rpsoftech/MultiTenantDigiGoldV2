-- name: ExportByUUID :one
SELECT * FROM tenant_exports WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid);
