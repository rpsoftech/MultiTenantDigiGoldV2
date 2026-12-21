-- name: GetCustomerID :one
SELECT id FROM customers WHERE uuid = sqlc.arg(uuid);
