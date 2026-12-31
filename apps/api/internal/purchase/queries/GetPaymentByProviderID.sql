-- name: GetPaymentByProviderID :one
SELECT * FROM purchase_payments
WHERE tenant_id = sqlc.arg(tenant_id) AND provider = sqlc.arg(provider) AND provider_payment_id = sqlc.arg(provider_payment_id);
