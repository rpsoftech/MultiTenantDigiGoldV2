-- name: LockTenantDomains :many
-- Locks every domain of the tenant, so two changes of which one is primary or which one goes cannot cross.
SELECT domain, is_primary, verified_at FROM tenant_domains
WHERE tenant_id = sqlc.arg(tenant_id)::bigint ORDER BY id FOR UPDATE;
