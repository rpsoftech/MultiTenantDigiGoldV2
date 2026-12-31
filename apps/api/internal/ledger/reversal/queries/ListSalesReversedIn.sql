-- name: ListSalesReversedIn :many
-- The metal sales of one tenant created before from_time that got a reversing entry in [from_time, to_time), for the
-- daily reconciliation. reversed_mg is everything reversed before to_time.
SELECT t.uuid::text AS transaction_uuid, t.quote_id::bigint AS quote_id, w.metal::text AS metal, t.quantity_mg,
       (-sum(r.quantity_mg))::bigint AS reversed_mg
FROM ledger_entries r
JOIN transactions t ON t.id = r.transaction_id
JOIN wallets w ON w.id = t.wallet_id
WHERE r.tenant_id = sqlc.arg(tenant_id) AND t.tenant_id = sqlc.arg(tenant_id)
  AND r.reverses_entry_id IS NOT NULL AND r.created_at < sqlc.arg(to_time)
  AND t.type IN ('buy_online', 'buy_counter', 'sip_buy') AND t.status = 'completed'
  AND t.quote_id IS NOT NULL AND t.created_at < sqlc.arg(from_time)
GROUP BY t.id, w.metal
HAVING max(r.created_at) >= sqlc.arg(from_time)
ORDER BY t.id;
