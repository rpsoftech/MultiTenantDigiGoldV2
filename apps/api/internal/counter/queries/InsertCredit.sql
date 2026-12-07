-- name: InsertCredit :one
INSERT INTO counter_credit_requests (uuid, tenant_id, customer_id, staff_id, metal, amount_paise, discount_paise,
    quote_id, otp_hash, otp_expires_at, idempotency_key, created_at)
SELECT $1::uuid, $2, $3, $4, $5::metal_t, $6, $7, q.id, $9, $10, $11, $12
FROM rate_quotes q
WHERE q.uuid = $8::uuid AND q.customer_id = $3
ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
RETURNING id;
