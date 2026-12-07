-- name: GetTransactionByKey :one
SELECT t.id, t.uuid::text, t.wallet_id, t.customer_id, t.type::text, t.quantity_mg, t.amount_paise,
       t.rate_paise_g, t.discount_paise, t.created_at
FROM transactions t
WHERE t.tenant_id = $1 AND t.idempotency_key = $2;
