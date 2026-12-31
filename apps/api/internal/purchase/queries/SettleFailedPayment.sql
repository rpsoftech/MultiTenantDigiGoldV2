-- name: SettleFailedPayment :one
-- A payment first reported failed and later reported captured is settled in place.
UPDATE purchase_payments SET amount_paise = sqlc.arg(amount_paise), status = sqlc.arg(status), settle_reason = sqlc.narg(settle_reason),
    transaction_id = sqlc.narg(transaction_id), gateway_paid_at = sqlc.narg(gateway_paid_at), updated_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND status = 'failed'
RETURNING *;
