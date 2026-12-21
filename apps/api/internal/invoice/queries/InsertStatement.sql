-- name: InsertStatement :one
INSERT INTO statements (tenant_id, customer_id, period_start, window_start, window_end, seller_name, buyer_name, gold_opening_mg, gold_credit_mg,
    gold_debit_mg, gold_closing_mg, silver_opening_mg, silver_credit_mg, silver_debit_mg, silver_closing_mg, line_count, issued_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(customer_id), sqlc.arg(period_start)::date, sqlc.arg(window_start), sqlc.arg(window_end),
    sqlc.arg(seller_name), sqlc.arg(buyer_name), sqlc.arg(gold_opening_mg), sqlc.arg(gold_credit_mg), sqlc.arg(gold_debit_mg), sqlc.arg(gold_closing_mg),
    sqlc.arg(silver_opening_mg), sqlc.arg(silver_credit_mg), sqlc.arg(silver_debit_mg), sqlc.arg(silver_closing_mg),
    sqlc.arg(line_count), sqlc.arg(issued_at))
RETURNING *;
