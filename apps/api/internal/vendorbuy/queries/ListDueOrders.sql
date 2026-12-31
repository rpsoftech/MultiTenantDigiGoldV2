-- name: ListDueOrders :many
-- Orders to send now (needs SetVendorOrderScan). The shops take turns, each oldest first, so a shop with many waiting
-- orders does not hold the others back.
SELECT tenant_id, uuid::text AS uuid
FROM (
    SELECT tenant_id, uuid, next_attempt_at, id,
           row_number() OVER (PARTITION BY tenant_id ORDER BY next_attempt_at, id) AS turn
    FROM vendor_orders
    WHERE status = 'pending' AND next_attempt_at <= sqlc.arg(now)::timestamptz
      AND (lease_until IS NULL OR lease_until <= sqlc.arg(now)::timestamptz)
) due
ORDER BY turn, next_attempt_at, id
LIMIT sqlc.arg(max_rows)::int;
