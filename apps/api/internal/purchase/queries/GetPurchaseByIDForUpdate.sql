-- name: GetPurchaseByIDForUpdate :one
SELECT * FROM purchases WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) FOR UPDATE;
