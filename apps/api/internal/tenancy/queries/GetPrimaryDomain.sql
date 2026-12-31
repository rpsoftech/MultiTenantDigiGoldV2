-- name: GetPrimaryDomain :one
-- The domain links to the shop use. The order makes a verified domain stand in if none is marked primary.
SELECT domain FROM tenant_domains
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND verified_at IS NOT NULL
ORDER BY is_primary DESC, id LIMIT 1;
