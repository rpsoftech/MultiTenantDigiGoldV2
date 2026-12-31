-- name: InsertPurchase :one
-- A retry with the same idempotency key inserts nothing and returns no row.
INSERT INTO purchases (tenant_id, customer_id, metal, price_mode, quote_id, amount_paise, quantity_mg, request_amount_paise, request_quantity_mg, rate_paise_g,
    lock_expires_at, provider, idempotency_key, created_at, updated_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(customer_id), sqlc.arg(metal)::text::metal_t, sqlc.arg(price_mode)::text::price_mode_t,
    sqlc.arg(quote_id), sqlc.arg(amount_paise), sqlc.arg(quantity_mg), sqlc.narg(request_amount_paise), sqlc.narg(request_quantity_mg), sqlc.arg(rate_paise_g), sqlc.arg(lock_expires_at),
    sqlc.arg(provider), sqlc.arg(idempotency_key), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
RETURNING *;
