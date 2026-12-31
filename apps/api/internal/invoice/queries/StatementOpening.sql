-- name: StatementOpening :many
-- The customer's balance per metal just before the window, summed from the ledger.
SELECT w.metal::text AS metal, COALESCE(SUM(e.quantity_mg), 0)::bigint AS balance_mg
FROM ledger_entries e
JOIN wallets w ON w.id = e.wallet_id
WHERE e.tenant_id = sqlc.arg(tenant_id) AND w.customer_id = sqlc.arg(customer_id) AND e.created_at < sqlc.arg(window_start)
GROUP BY w.metal;
