-- name: GetCustomerSubject :one
SELECT uuid::text FROM customers WHERE tenant_id = $1 AND id = $2;
