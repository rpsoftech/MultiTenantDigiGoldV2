-- name: ListDueOrders :many
-- Orders to send now, oldest first (needs SetVendorOrderScan).
SELECT tenant_id, uuid::text AS uuid FROM vendor_orders
WHERE status = 'pending' AND next_attempt_at <= sqlc.arg(now)::timestamptz
  AND (lease_until IS NULL OR lease_until <= sqlc.arg(now)::timestamptz)
ORDER BY next_attempt_at, id
LIMIT sqlc.arg(max_rows)::int;
