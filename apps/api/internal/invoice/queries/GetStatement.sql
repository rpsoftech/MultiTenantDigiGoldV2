-- name: GetStatement :one
-- customer_id is 0 for staff.
SELECT * FROM statements
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)::uuid
  AND (sqlc.arg(customer_id)::bigint = 0 OR customer_id = sqlc.arg(customer_id)::bigint);
