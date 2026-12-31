-- name: GetPurchaseByOrderForUpdate :one
-- Takes the row lock that makes a webhook and a client confirmation for one order run one after the other.
SELECT * FROM purchases
WHERE tenant_id = sqlc.arg(tenant_id) AND provider = sqlc.arg(provider) AND provider_order_id = sqlc.arg(provider_order_id)
FOR UPDATE;
