-- name: InsertPrimaryDomain :exec
INSERT INTO tenant_domains (tenant_id, domain, is_primary) VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(domain), true);
