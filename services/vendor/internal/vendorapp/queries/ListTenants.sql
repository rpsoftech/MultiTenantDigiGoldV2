-- name: ListTenants :many
SELECT id, uuid::text, name, status::text FROM tenants ORDER BY id;
