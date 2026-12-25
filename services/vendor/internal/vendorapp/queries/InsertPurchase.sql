-- name: InsertPurchase :one
INSERT INTO vendor_purchases (tenant_id, client_id, idempotency_key, request_hash, reference, metal, quantity_mg,
                              rate_id, rate_paise_g, amount_paise)
VALUES ($1, $2, $3, $4, $5, $6::metal_t, $7, $8, $9, $10)
ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
RETURNING uuid::text, created_at;
