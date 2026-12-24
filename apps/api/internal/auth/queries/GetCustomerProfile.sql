-- name: GetCustomerProfile :one
SELECT COALESCE(first_name, '')::text AS first_name, COALESCE(last_name, '')::text AS last_name,
       COALESCE(address, '')::text AS address, COALESCE(email, '')::text AS email
FROM customers
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(id)::bigint;
