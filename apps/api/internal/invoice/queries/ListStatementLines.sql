-- name: ListStatementLines :many
SELECT line_no, occurred_at, transaction_uuid::text AS transaction_uuid, entry_uuid::text AS entry_uuid, txn_type::text AS txn_type,
       metal::text AS metal, quantity_mg, amount_paise, rate_paise_g, balance_mg
FROM statement_lines
WHERE tenant_id = sqlc.arg(tenant_id) AND statement_id = sqlc.arg(statement_id)
ORDER BY line_no;
