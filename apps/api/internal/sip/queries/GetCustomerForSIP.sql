-- name: GetCustomerForSIP :one
SELECT id FROM customers WHERE uuid = sqlc.arg(uuid)::uuid;
