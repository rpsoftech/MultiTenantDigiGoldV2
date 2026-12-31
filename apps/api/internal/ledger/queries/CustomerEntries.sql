-- name: CustomerEntries :many
-- One page of a customer's ledger entries, newest first. $2 is the uuid of the last entry of the previous page
-- (empty for the first page); it only counts when it is this customer's own entry.
SELECT e.uuid::text, CASE WHEN e.reverses_entry_id IS NULL THEN t.type::text ELSE 'reversal' END,
       e.metal::text, e.quantity_mg, e.amount_paise, e.created_at,
       CASE WHEN e.reverses_entry_id IS NULL AND t.type IN ('buy_online', 'buy_counter', 'sip_buy') THEN t.uuid::text
            ELSE '' END
FROM ledger_entries e
JOIN wallets w ON w.id = e.wallet_id
JOIN transactions t ON t.id = e.transaction_id
WHERE w.customer_id = $1
  AND ($2::text = '' OR (e.created_at, e.id) < (
        SELECT b.created_at, b.id FROM ledger_entries b
        JOIN wallets bw ON bw.id = b.wallet_id
        WHERE b.uuid = NULLIF($2::text, '')::uuid AND bw.customer_id = $1))
ORDER BY e.created_at DESC, e.id DESC
LIMIT $3;
