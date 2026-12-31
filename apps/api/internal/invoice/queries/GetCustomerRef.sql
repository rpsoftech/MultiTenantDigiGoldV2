-- name: GetCustomerRef :one
SELECT id, uuid::text AS uuid, first_name, last_name FROM customers WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id);
