-- name: GetSale :one
-- A buy transaction as the invoice needs it. customer_id is 0 for staff, who may read any customer of the tenant.
-- reversed is true when the ledger holds a reversing entry for the sale.
SELECT t.id, t.uuid::text AS transaction_uuid, t.customer_id, t.type::text AS txn_type, t.status::text AS status,
       t.created_at, w.metal::text AS metal, t.quantity_mg, t.rate_paise_g, t.amount_paise, t.discount_paise,
       COALESCE(q.gst_bps, 0)::int AS gst_bps,
       EXISTS (SELECT 1 FROM ledger_entries r JOIN ledger_entries o ON o.id = r.reverses_entry_id
                WHERE o.transaction_id = t.id)::boolean AS reversed,
       c.first_name, c.last_name, c.address
FROM transactions t
JOIN wallets w ON w.id = t.wallet_id
JOIN customers c ON c.id = t.customer_id
LEFT JOIN rate_quotes q ON q.id = t.quote_id
WHERE t.tenant_id = sqlc.arg(tenant_id) AND t.uuid = sqlc.arg(transaction_uuid)::uuid
  AND (sqlc.arg(customer_id)::bigint = 0 OR t.customer_id = sqlc.arg(customer_id)::bigint);
