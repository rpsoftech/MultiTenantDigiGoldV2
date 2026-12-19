-- name: InsertSIPPayment :exec
-- The collected money behind a transaction, by provider and the provider's own reference.
INSERT INTO payments (tenant_id, transaction_id, provider, provider_payment_id, status, amount_paise, created_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(transaction_id), sqlc.arg(provider), sqlc.arg(provider_payment_id),
        sqlc.arg(status), sqlc.arg(amount_paise), sqlc.arg(now))
ON CONFLICT (provider, provider_payment_id) DO NOTHING;
