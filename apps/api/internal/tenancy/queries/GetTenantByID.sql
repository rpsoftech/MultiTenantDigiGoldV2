-- name: GetTenantByID :one
-- The tenant of the transaction (policy tenant_isolation): used to check the status of a tenant found another way.
SELECT id, uuid::text AS uuid, name, status::text AS status, export_until
FROM tenants WHERE id = sqlc.arg(id);
