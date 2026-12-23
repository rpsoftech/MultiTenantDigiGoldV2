-- name: ExportTransactions :many
SELECT t.uuid::text AS uuid, t.customer_id, t.type::text AS type,
       (r.transaction_id IS NOT NULL)::boolean AS reversed,
       COALESCE(t.payment_mode::text, '')::text AS payment_mode, w.metal::text AS metal, t.quantity_mg, t.amount_paise,
       t.discount_paise, t.rate_paise_g, COALESCE(t.note, '')::text AS note, t.created_at
FROM transactions t
JOIN wallets w ON w.id = t.wallet_id
-- Joined once, as in PeriodTotals: no index leads from a transaction to its entries, so EXISTS per row is far slower.
LEFT JOIN (SELECT DISTINCT transaction_id FROM ledger_entries WHERE reverses_entry_id IS NOT NULL) r
       ON r.transaction_id = t.id
WHERE t.status IN ('completed', 'reversed')
  AND t.created_at >= sqlc.arg(since)::timestamptz AND t.created_at < sqlc.arg(until)::timestamptz
ORDER BY t.created_at, t.id
LIMIT sqlc.arg(max_rows);
