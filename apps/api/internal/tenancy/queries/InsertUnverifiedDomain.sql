-- name: InsertUnverifiedDomain :execrows
-- Adds nothing when the domain is taken, by this tenant or another: the unique index decides races.
INSERT INTO tenant_domains (tenant_id, domain, is_primary, verified_at)
VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(domain), false, NULL)
ON CONFLICT (domain) DO NOTHING;
