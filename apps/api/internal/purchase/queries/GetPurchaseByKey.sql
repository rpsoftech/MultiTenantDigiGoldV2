-- name: GetPurchaseByKey :one
SELECT * FROM purchases WHERE tenant_id = sqlc.arg(tenant_id) AND idempotency_key = sqlc.arg(idempotency_key);
