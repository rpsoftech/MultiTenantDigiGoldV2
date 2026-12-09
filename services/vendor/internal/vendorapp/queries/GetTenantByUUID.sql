-- name: GetTenantByUUID :one
SELECT id, uuid::text, name, status::text FROM tenants WHERE uuid::text = $1;
