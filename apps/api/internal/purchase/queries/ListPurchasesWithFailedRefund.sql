-- name: ListPurchasesWithFailedRefund :many
-- The purchases of the shop with a payment in refund_failed, newest first.
SELECT * FROM purchases p
WHERE p.tenant_id = sqlc.arg(tenant_id)
  AND EXISTS (SELECT 1 FROM purchase_payments x WHERE x.purchase_id = p.id AND x.status = 'refund_failed')
  AND (sqlc.narg(before_uuid)::uuid IS NULL OR (p.created_at, p.id) <
      (SELECT b.created_at, b.id FROM purchases b WHERE b.tenant_id = sqlc.arg(tenant_id) AND b.uuid = sqlc.narg(before_uuid)::uuid))
ORDER BY p.created_at DESC, p.id DESC
LIMIT sqlc.arg(max_rows);
