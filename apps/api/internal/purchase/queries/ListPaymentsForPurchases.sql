-- name: ListPaymentsForPurchases :many
SELECT * FROM purchase_payments
WHERE tenant_id = sqlc.arg(tenant_id) AND purchase_id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY id;
