-- name: GetCustomerByUUID :one
SELECT id, uuid::text AS uuid, kyc_tier::text AS kyc_tier
FROM customers
WHERE uuid = sqlc.arg(customer_uuid)::uuid;
