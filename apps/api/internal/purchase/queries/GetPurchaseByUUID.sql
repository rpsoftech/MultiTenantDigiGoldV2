-- name: GetPurchaseByUUID :one
SELECT * FROM purchases WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid);
