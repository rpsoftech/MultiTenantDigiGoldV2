-- name: BalanceFor :one
SELECT COALESCE(SUM(l.quantity_mg), 0)::bigint
FROM wallets w
LEFT JOIN ledger_entries l ON l.wallet_id = w.id
WHERE w.customer_id = $1 AND w.metal = $2::metal_t;
