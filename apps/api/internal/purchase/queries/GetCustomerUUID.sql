-- name: GetCustomerUUID :one
SELECT uuid FROM customers WHERE id = sqlc.arg(id);
