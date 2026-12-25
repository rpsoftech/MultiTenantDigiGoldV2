-- name: SetDomainVerified :execrows
UPDATE tenant_domains SET verified_at = sqlc.arg(now)::timestamptz
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND domain = sqlc.arg(domain) AND verified_at IS NULL;
