-- name: ListOrdersForRecon :many
-- The vendor orders of one tenant whose sale was created in [from, to), for the daily reconciliation. The trigger
-- gives an order the time of its sale.
SELECT transaction_uuid::text AS transaction_uuid, metal::text AS metal, quantity_mg, status::text AS status
FROM vendor_orders
WHERE tenant_id = sqlc.arg(tenant_id) AND created_at >= sqlc.arg(from_time) AND created_at < sqlc.arg(to_time)
ORDER BY id;
