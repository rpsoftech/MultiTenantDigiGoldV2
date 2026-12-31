-- name: FindCustomerByPhone :one
SELECT id, uuid::text AS uuid, trim(concat_ws(' ', first_name, last_name))::text AS name, phone,
       kyc_tier::text AS kyc_tier
FROM customers
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND phone = sqlc.arg(phone);
