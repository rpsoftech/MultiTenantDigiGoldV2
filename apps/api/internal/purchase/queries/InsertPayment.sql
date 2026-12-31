-- name: InsertPayment :one
INSERT INTO purchase_payments (tenant_id, purchase_id, provider, provider_payment_id, amount_paise, status, settle_reason,
    transaction_id, gateway_paid_at, created_at, updated_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(purchase_id), sqlc.arg(provider), sqlc.arg(provider_payment_id), sqlc.arg(amount_paise),
    sqlc.arg(status), sqlc.narg(settle_reason), sqlc.narg(transaction_id), sqlc.narg(gateway_paid_at), sqlc.arg(now), sqlc.arg(now))
RETURNING *;
