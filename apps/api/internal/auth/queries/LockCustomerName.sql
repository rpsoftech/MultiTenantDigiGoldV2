-- name: LockCustomerName :one
-- The name on file and whether KYC verified it, with the row locked so that KYC cannot raise the tier between this
-- check and the write.
SELECT COALESCE(first_name, '')::text AS first_name, COALESCE(last_name, '')::text AS last_name,
       (kyc_tier = 'full')::boolean AS verified
FROM customers
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(id)::bigint
FOR NO KEY UPDATE;
