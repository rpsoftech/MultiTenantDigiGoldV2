-- name: FailDelivery :execrows
-- The dead letter state: retries are used up, or no retry can help. Idempotent: only a pending delivery moves.
UPDATE webhook_deliveries SET status = 'failed', last_error = coalesce(sqlc.narg(error)::text, last_error)
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)::uuid AND status = 'pending';
