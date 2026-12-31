-- name: GetStatementByPeriod :one
SELECT * FROM statements WHERE tenant_id = sqlc.arg(tenant_id) AND customer_id = sqlc.arg(customer_id) AND period_start = sqlc.arg(period_start)::date;
