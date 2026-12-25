-- name: GetCustomer :one
SELECT id, phone FROM customers WHERE uuid = $1::uuid;
