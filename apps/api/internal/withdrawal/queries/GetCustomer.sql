-- name: GetCustomer :one
SELECT id, phone FROM customers WHERE id = $1;
