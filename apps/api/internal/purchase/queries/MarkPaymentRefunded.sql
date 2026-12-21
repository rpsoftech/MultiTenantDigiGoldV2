-- name: MarkPaymentRefunded :one
UPDATE purchase_payments SET status = 'refunded', provider_refund_id = sqlc.arg(provider_refund_id), refunded_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND status IN ('refund_due', 'refund_failed')
RETURNING *;
