-- name: GetCustomerByUUID :one
SELECT id, uuid::text AS uuid, trim(concat_ws(' ', first_name, last_name))::text AS name, phone,
       COALESCE(email, '')::text AS email, COALESCE(address, '')::text AS address, kyc_tier::text AS kyc_tier,
       kyc_verified_at, created_at
FROM customers
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND uuid = sqlc.arg(customer_uuid)::uuid;
