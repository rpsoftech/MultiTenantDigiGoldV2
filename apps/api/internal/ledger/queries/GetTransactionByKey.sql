-- name: GetTransactionByKey :one
SELECT t.id, t.uuid::text, t.wallet_id, t.customer_id, w.metal::text, t.type::text, COALESCE(t.payment_mode::text, ''),
       COALESCE(t.quote_id, 0), t.quantity_mg, t.amount_paise, t.rate_paise_g, t.discount_paise,
       COALESCE((SELECT sum(e.amount_paise) FROM ledger_entries e WHERE e.transaction_id = t.id AND e.reverses_entry_id IS NULL), 0)::bigint,
       t.created_at
FROM transactions t
JOIN wallets w ON w.id = t.wallet_id
WHERE t.tenant_id = $1 AND t.idempotency_key = $2;
