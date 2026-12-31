-- name: SetTenantName :execrows
UPDATE tenants SET name = sqlc.arg(name) WHERE id = sqlc.arg(id)::bigint AND name <> sqlc.arg(name);
