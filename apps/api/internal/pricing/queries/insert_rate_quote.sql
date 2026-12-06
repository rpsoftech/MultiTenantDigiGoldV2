-- name: InsertRateQuote :one
INSERT INTO rate_quotes (
    tenant_id, customer_id, metal, price_mode, base_rate_paise_g, margin_paise_g, gst_paise_g,
    final_rate_paise_g, amount_paise, quantity_mg, gst_bps, margin_type, margin_value, created_at, expires_at)
VALUES ($1, $2, $3::metal_t, $4::price_mode_t, $5, $6, $7, $8, $9, $10, $11, $12::margin_type_t, $13, $14, $15)
RETURNING uuid::text;
