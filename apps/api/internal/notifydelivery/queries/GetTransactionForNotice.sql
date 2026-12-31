-- name: GetTransactionForNotice :one
-- What a receipt, purchase or SIP message says about one transaction, read when the message is sent so the event
-- itself holds only the transaction uuid. balance_mg is the wallet balance right after this movement.
SELECT t.uuid, t.type::text AS type, c.uuid AS customer_uuid, t.amount_paise, t.quantity_mg, t.rate_paise_g,
       t.discount_paise, t.completed_at, l.metal::text AS metal,
       (SELECT COALESCE(SUM(l2.quantity_mg), 0)::bigint FROM ledger_entries l2
         WHERE l2.wallet_id = t.wallet_id AND l2.id <= l.id) AS balance_mg
FROM transactions t
JOIN customers c ON c.id = t.customer_id
JOIN LATERAL (
    SELECT id, metal FROM ledger_entries
    WHERE transaction_id = t.id AND reverses_entry_id IS NULL
    ORDER BY id LIMIT 1
) l ON true
WHERE t.tenant_id = sqlc.arg(tenant_id) AND t.uuid = sqlc.arg(uuid);
