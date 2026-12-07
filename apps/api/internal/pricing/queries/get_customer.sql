-- name: GetCustomerByUUID :one
SELECT id, uuid::text, kyc_tier::text
FROM customers
WHERE uuid = $1::uuid;
