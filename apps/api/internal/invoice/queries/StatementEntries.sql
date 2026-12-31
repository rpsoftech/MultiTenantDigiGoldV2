-- name: StatementEntries :many
-- The customer's ledger entries inside [window_start, window_end), oldest first.
SELECT e.uuid::text AS entry_uuid, t.uuid::text AS transaction_uuid, t.type::text AS txn_type, e.metal::text AS metal,
       e.quantity_mg, e.amount_paise, t.rate_paise_g, e.created_at
FROM ledger_entries e
JOIN wallets w ON w.id = e.wallet_id
JOIN transactions t ON t.id = e.transaction_id
WHERE e.tenant_id = sqlc.arg(tenant_id) AND w.customer_id = sqlc.arg(customer_id)
  AND e.created_at >= sqlc.arg(window_start) AND e.created_at < sqlc.arg(window_end)
ORDER BY e.created_at, e.id;
