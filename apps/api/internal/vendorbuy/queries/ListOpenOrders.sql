-- name: ListOpenOrders :many
-- The shop's orders that are waiting or failed, newest first. before_uuid is the last order of the page before.
SELECT o.uuid::text AS uuid, o.transaction_uuid::text AS transaction_uuid, o.metal::text AS metal, o.quantity_mg,
    o.status::text AS status, o.attempts, coalesce(o.last_error_code, '')::text AS error_code, o.created_at
FROM vendor_orders o
WHERE o.tenant_id = sqlc.arg(tenant_id) AND o.status <> 'confirmed'
  AND (sqlc.narg(before_uuid)::uuid IS NULL OR (o.created_at, o.id) <
      (SELECT b.created_at, b.id FROM vendor_orders b WHERE b.tenant_id = sqlc.arg(tenant_id) AND b.uuid = sqlc.narg(before_uuid)::uuid))
ORDER BY o.created_at DESC, o.id DESC
LIMIT sqlc.arg(max_rows)::int;
