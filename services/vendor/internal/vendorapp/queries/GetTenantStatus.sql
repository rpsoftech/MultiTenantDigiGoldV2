-- name: GetTenantStatus :one
SELECT status::text FROM tenants WHERE id = $1;
