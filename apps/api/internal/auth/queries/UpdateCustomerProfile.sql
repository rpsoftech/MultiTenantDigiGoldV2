-- name: UpdateCustomerProfile :execrows
-- An empty value is stored as NULL.
UPDATE customers
SET first_name = sqlc.arg(first_name)::text, last_name = NULLIF(sqlc.arg(last_name)::text, ''),
    address = NULLIF(sqlc.arg(address)::text, ''), email = NULLIF(sqlc.arg(email)::text, '')
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(id)::bigint;
