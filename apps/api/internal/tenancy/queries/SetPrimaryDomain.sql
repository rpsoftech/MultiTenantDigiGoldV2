-- name: SetPrimaryDomain :exec
UPDATE tenant_domains SET is_primary = (domain = sqlc.arg(domain)::text)
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND is_primary IS DISTINCT FROM (domain = sqlc.arg(domain)::text);
