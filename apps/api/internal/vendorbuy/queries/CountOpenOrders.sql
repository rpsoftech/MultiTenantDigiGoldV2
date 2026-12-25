-- name: CountOpenOrders :one
SELECT count(*) FILTER (WHERE status = 'pending') AS waiting, count(*) FILTER (WHERE status = 'failed') AS failed
FROM vendor_orders WHERE tenant_id = sqlc.arg(tenant_id) AND status <> 'confirmed';
