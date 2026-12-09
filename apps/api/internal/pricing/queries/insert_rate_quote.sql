-- name: InsertRateQuote :one
INSERT INTO rate_quotes (
    tenant_id, customer_id, metal, price_mode, base_rate_paise_g, margin_paise_g, gst_paise_g,
    final_rate_paise_g, amount_paise, quantity_mg, gst_bps, margin_type, margin_value, created_at, expires_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(customer_id), sqlc.arg(metal)::metal_t, sqlc.arg(price_mode)::price_mode_t,
        sqlc.arg(base_rate_paise_g), sqlc.arg(margin_paise_g), sqlc.arg(gst_paise_g), sqlc.arg(final_rate_paise_g),
        sqlc.arg(amount_paise), sqlc.arg(quantity_mg), sqlc.arg(gst_bps), sqlc.arg(margin_type)::margin_type_t,
        sqlc.arg(margin_value), sqlc.arg(created_at), sqlc.arg(expires_at))
RETURNING uuid::text AS uuid;
