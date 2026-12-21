-- name: ListPaymentsForPurchase :many
SELECT * FROM purchase_payments WHERE tenant_id = sqlc.arg(tenant_id) AND purchase_id = sqlc.arg(purchase_id) ORDER BY id;
