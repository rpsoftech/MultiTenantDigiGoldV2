-- name: CustomerUUID :one
-- The public id of a customer of the tenant in the transaction.
SELECT uuid::text AS uuid FROM customers WHERE id = sqlc.arg(customer_id);
