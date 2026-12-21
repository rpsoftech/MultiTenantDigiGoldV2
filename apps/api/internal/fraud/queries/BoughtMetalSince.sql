-- name: BoughtMetalSince :one
-- Milligrams of one metal bought by the customer from a time on.
SELECT COALESCE(sum(t.quantity_mg), 0)::bigint AS mg FROM transactions t
JOIN wallets w ON w.id = t.wallet_id
WHERE t.customer_id = sqlc.arg(customer_id) AND w.metal = sqlc.arg(metal)::metal_t AND t.status <> 'failed' AND t.quantity_mg > 0
  AND t.type IN ('buy_online', 'buy_counter', 'sip_buy')
  AND t.created_at >= sqlc.arg(since) AND t.created_at <= sqlc.arg(until);
