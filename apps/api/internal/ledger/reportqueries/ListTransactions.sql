-- name: ListTransactions :many
-- One page of the shop's movements, newest first: the same rows as the CSV export. Empty filters match everything,
-- customer_id 0 is every customer.
SELECT t.uuid::text AS uuid, t.customer_id, t.type::text AS type,
       EXISTS (SELECT 1 FROM ledger_entries r
               WHERE r.tenant_id = t.tenant_id AND r.transaction_id = t.id AND r.reverses_entry_id IS NOT NULL)::boolean AS reversed,
       COALESCE(t.payment_mode::text, '')::text AS payment_mode, w.metal::text AS metal, t.quantity_mg, t.amount_paise,
       t.rate_paise_g, t.created_at
FROM transactions t
JOIN wallets w ON w.id = t.wallet_id
WHERE t.tenant_id = sqlc.arg(tenant_id)::bigint
  AND t.status IN ('completed', 'reversed')
  AND t.created_at >= sqlc.arg(since)::timestamptz AND t.created_at < sqlc.arg(until)::timestamptz
  AND (t.created_at, t.uuid) < (sqlc.arg(after_at)::timestamptz, sqlc.arg(after_uuid)::uuid)
  AND (sqlc.arg(type)::text = '' OR t.type::text = sqlc.arg(type)::text)
  AND (sqlc.arg(metal)::text = '' OR w.metal::text = sqlc.arg(metal)::text)
  AND (sqlc.arg(customer_id)::bigint = 0 OR t.customer_id = sqlc.arg(customer_id)::bigint)
ORDER BY t.created_at DESC, t.uuid DESC
LIMIT sqlc.arg(max_rows);
