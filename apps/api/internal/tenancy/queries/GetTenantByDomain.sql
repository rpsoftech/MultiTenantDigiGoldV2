-- name: GetTenantByDomain :one
SELECT t.id, t.uuid::text AS uuid, t.name, t.status::text AS status, t.export_until
FROM tenant_domains d JOIN tenants t ON t.id = d.tenant_id
WHERE d.domain = sqlc.arg(domain);
