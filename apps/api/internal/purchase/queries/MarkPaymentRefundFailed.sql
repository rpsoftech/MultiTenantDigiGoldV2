-- name: MarkPaymentRefundFailed :one
-- refund_id is the gateway's refund that failed, null when our own tries ran out. A payment recorded as refunded moves
-- only for the very refund it recorded. A late repeat about an earlier failed refund changes nothing.
UPDATE purchase_payments SET status = 'refund_failed', provider_refund_id = COALESCE(sqlc.narg(refund_id)::text, provider_refund_id),
    refunded_at = NULL, updated_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND (
    (status = 'refund_due' AND (sqlc.narg(refund_id)::text IS NULL OR provider_refund_id IS DISTINCT FROM sqlc.narg(refund_id)::text))
    OR (status = 'refunded' AND provider_refund_id = sqlc.narg(refund_id)::text)
    OR (status = 'refund_failed' AND provider_refund_id IS NULL AND sqlc.narg(refund_id)::text IS NOT NULL))
RETURNING *;
