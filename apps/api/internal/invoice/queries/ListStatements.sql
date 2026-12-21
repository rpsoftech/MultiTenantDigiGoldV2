-- name: ListStatements :many
SELECT * FROM statements
WHERE tenant_id = sqlc.arg(tenant_id) AND customer_id = sqlc.arg(customer_id)
ORDER BY period_start DESC
LIMIT sqlc.arg(max_rows);
