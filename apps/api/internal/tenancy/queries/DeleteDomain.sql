-- name: DeleteDomain :exec
DELETE FROM tenant_domains WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND domain = sqlc.arg(domain);
