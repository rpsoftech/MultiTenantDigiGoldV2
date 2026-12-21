-- name: MarkPaymentRefundFailed :one
UPDATE purchase_payments SET status = 'refund_failed', updated_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND status = 'refund_due'
RETURNING *;
