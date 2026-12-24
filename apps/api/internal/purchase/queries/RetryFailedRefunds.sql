-- name: RetryFailedRefunds :many
-- The id of a refund that failed stays on the row: it gives the next try its own gateway key.
UPDATE purchase_payments SET status = 'refund_due', retry_key = sqlc.arg(retry_key)::text, updated_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND purchase_id = sqlc.arg(purchase_id) AND status = 'refund_failed'
RETURNING *;
