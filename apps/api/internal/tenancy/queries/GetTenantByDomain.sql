-- name: GetTenantByDomain :one
-- Only a verified domain opens a shop: one that was added and not yet checked resolves to nothing.
SELECT t.id, t.uuid::text AS uuid, t.name, t.status::text AS status, t.export_until
FROM tenant_domains d JOIN tenants t ON t.id = d.tenant_id
WHERE d.domain = sqlc.arg(domain) AND d.verified_at IS NOT NULL;
