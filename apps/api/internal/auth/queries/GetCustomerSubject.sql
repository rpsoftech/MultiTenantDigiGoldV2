-- name: GetCustomerSubject :one
SELECT uuid::text AS uuid FROM customers WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id);
