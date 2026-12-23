-- name: ListSales :many
-- The metal sales of one tenant created in [from, to), for the daily reconciliation against vendor orders. The same
-- types and status as the trigger that queues vendor orders (migration 0028).
SELECT t.uuid::text AS transaction_uuid, t.quote_id::bigint AS quote_id, w.metal::text AS metal, t.quantity_mg
FROM transactions t
JOIN wallets w ON w.id = t.wallet_id
WHERE t.tenant_id = sqlc.arg(tenant_id) AND t.type IN ('buy_online', 'buy_counter', 'sip_buy') AND t.status = 'completed'
  AND t.quote_id IS NOT NULL
  AND t.created_at >= sqlc.arg(from_time) AND t.created_at < sqlc.arg(to_time)
ORDER BY t.id;
