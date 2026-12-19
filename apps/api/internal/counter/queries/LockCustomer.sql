-- name: LockCustomer :exec
SELECT id FROM customers WHERE id = $1 FOR NO KEY UPDATE;
