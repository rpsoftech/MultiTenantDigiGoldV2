-- name: GetPaymentForUpdate :one
SELECT * FROM purchase_payments WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid) FOR UPDATE;
