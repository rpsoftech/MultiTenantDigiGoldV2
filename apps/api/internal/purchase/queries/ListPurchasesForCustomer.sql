-- name: ListPurchasesForCustomer :many
-- Newest first. before_uuid is the last purchase of the page before.
SELECT * FROM purchases p
WHERE p.tenant_id = sqlc.arg(tenant_id) AND p.customer_id = sqlc.arg(customer_id)
  AND (sqlc.narg(before_uuid)::uuid IS NULL OR (p.created_at, p.id) <
      (SELECT b.created_at, b.id FROM purchases b
       WHERE b.tenant_id = sqlc.arg(tenant_id) AND b.customer_id = sqlc.arg(customer_id) AND b.uuid = sqlc.narg(before_uuid)::uuid))
ORDER BY p.created_at DESC, p.id DESC
LIMIT sqlc.arg(max_rows);
