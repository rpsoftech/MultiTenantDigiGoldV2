-- name: InsertStatementLine :exec
INSERT INTO statement_lines (tenant_id, statement_id, line_no, occurred_at, transaction_uuid, entry_uuid, txn_type, metal, quantity_mg,
    amount_paise, rate_paise_g, balance_mg)
VALUES (sqlc.arg(tenant_id), sqlc.arg(statement_id), sqlc.arg(line_no), sqlc.arg(occurred_at), sqlc.arg(transaction_uuid)::uuid,
    sqlc.arg(entry_uuid)::uuid, sqlc.arg(txn_type)::text::txn_type_t, sqlc.arg(metal)::text::metal_t, sqlc.arg(quantity_mg),
    sqlc.arg(amount_paise), sqlc.arg(rate_paise_g), sqlc.arg(balance_mg));
