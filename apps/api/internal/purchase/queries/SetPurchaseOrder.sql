-- name: SetPurchaseOrder :execrows
-- Only the first order id sticks: a second writer (a retry that raced) changes nothing.
UPDATE purchases SET provider_order_id = sqlc.arg(provider_order_id), checkout_key = sqlc.arg(checkout_key), updated_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND provider_order_id IS NULL AND status = 'created';
