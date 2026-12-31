-- name: GetOrder :one
SELECT id, uuid::text AS uuid, transaction_uuid::text AS transaction_uuid, metal::text AS metal, quantity_mg,
    status::text AS status, attempts, coalesce(last_error_code, '')::text AS error_code, created_at
FROM vendor_orders WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)::uuid;
