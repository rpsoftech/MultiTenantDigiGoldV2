-- name: GetInvoiceBySale :one
SELECT * FROM invoices WHERE tenant_id = sqlc.arg(tenant_id) AND transaction_id = sqlc.arg(transaction_id) AND kind = sqlc.arg(kind);
