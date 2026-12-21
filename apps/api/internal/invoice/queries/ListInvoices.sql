-- name: ListInvoices :many
-- Newest first. customer_id 0 means every customer of the tenant (staff). before_id 0 starts at the newest.
SELECT * FROM invoices
WHERE tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.arg(customer_id)::bigint = 0 OR customer_id = sqlc.arg(customer_id)::bigint)
  AND (sqlc.arg(before_id)::bigint = 0 OR id < sqlc.arg(before_id)::bigint)
ORDER BY id DESC
LIMIT sqlc.arg(max_rows);
