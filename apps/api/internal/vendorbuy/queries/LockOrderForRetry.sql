-- name: LockOrderForRetry :one
-- Holds the order until the transaction ends, so two retries take turns.
SELECT id, status::text AS status, retry_key, transaction_uuid::text AS transaction_uuid, metal::text AS metal, quantity_mg, attempts
FROM vendor_orders WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)::uuid
FOR UPDATE;
