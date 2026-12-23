-- name: ListOrdersForSales :many
-- The vendor orders of one tenant for the given sales, for the daily reconciliation.
SELECT transaction_uuid::text AS transaction_uuid, metal::text AS metal, quantity_mg, status::text AS status
FROM vendor_orders
WHERE tenant_id = sqlc.arg(tenant_id) AND transaction_uuid = ANY(sqlc.arg(transaction_uuids)::text[]::uuid[])
ORDER BY id;
