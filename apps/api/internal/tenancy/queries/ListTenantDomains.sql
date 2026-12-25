-- name: ListTenantDomains :many
SELECT domain, is_primary, verified_at FROM tenant_domains
WHERE tenant_id = sqlc.arg(tenant_id)::bigint ORDER BY is_primary DESC, id;
