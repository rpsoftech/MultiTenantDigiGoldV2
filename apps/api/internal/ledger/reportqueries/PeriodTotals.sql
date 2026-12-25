-- name: PeriodTotals :many
-- Movements of one period by kind and metal. A reversed movement is counted apart and adds nothing to the sums.
SELECT t.type::text AS type, w.metal::text AS metal,
       count(*) FILTER (WHERE r.transaction_id IS NULL)::bigint AS movements,
       COALESCE(sum(t.amount_paise) FILTER (WHERE r.transaction_id IS NULL), 0)::bigint AS amount_paise,
       COALESCE(sum(abs(t.quantity_mg)) FILTER (WHERE r.transaction_id IS NULL), 0)::bigint AS quantity_mg,
       count(*) FILTER (WHERE r.transaction_id IS NOT NULL)::bigint AS reversed
FROM transactions t
JOIN wallets w ON w.id = t.wallet_id
LEFT JOIN (SELECT DISTINCT transaction_id FROM ledger_entries WHERE reverses_entry_id IS NOT NULL) r
       ON r.transaction_id = t.id
WHERE t.status IN ('completed', 'reversed')
  AND t.created_at >= sqlc.arg(since)::timestamptz AND t.created_at < sqlc.arg(until)::timestamptz
GROUP BY t.type, w.metal
ORDER BY t.type, w.metal;
