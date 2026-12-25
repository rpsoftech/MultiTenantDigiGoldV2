-- name: MarkPaymentRefunded :one
-- A refund that was reported failed never comes back as done under the same id.
UPDATE purchase_payments SET status = 'refunded', provider_refund_id = sqlc.arg(provider_refund_id), refunded_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND status IN ('refund_due', 'refund_failed')
  AND provider_refund_id IS DISTINCT FROM sqlc.arg(provider_refund_id)
RETURNING *;
