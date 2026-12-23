-- name: ExportTransactions :many
SELECT t.uuid::text AS uuid, t.customer_id, t.type::text AS type,
       (EXISTS (SELECT 1 FROM ledger_entries e WHERE e.transaction_id = t.id AND e.reverses_entry_id IS NOT NULL))::boolean AS reversed,
       COALESCE(t.payment_mode::text, '')::text AS payment_mode, w.metal::text AS metal, t.quantity_mg, t.amount_paise,
       t.discount_paise, t.rate_paise_g, COALESCE(t.note, '')::text AS note, t.created_at
FROM transactions t
JOIN wallets w ON w.id = t.wallet_id
WHERE t.status IN ('completed', 'reversed')
  AND t.created_at >= sqlc.arg(since)::timestamptz AND t.created_at < sqlc.arg(until)::timestamptz
ORDER BY t.created_at, t.id
LIMIT sqlc.arg(max_rows);
