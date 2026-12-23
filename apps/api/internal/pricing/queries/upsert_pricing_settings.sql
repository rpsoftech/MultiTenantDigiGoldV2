-- name: UpsertPricingSettings :one
-- The limits (minimum purchase, KYC limits) are not set here: a new row takes the column defaults and an old row
-- keeps its values.
INSERT INTO pricing_settings (tenant_id, metal, price_mode, fixed_rate_paise_g, margin_type, margin_value,
    gst_enabled, gst_bps, weekend_trading, updated_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(metal)::metal_t, sqlc.arg(price_mode)::price_mode_t,
    NULLIF(sqlc.arg(fixed_rate_paise_g)::bigint, 0), sqlc.arg(margin_type)::margin_type_t, sqlc.arg(margin_value),
    sqlc.arg(gst_enabled), sqlc.arg(gst_bps), sqlc.arg(weekend_trading), clock_timestamp())
ON CONFLICT (tenant_id, metal) DO UPDATE SET price_mode = EXCLUDED.price_mode,
    fixed_rate_paise_g = EXCLUDED.fixed_rate_paise_g, margin_type = EXCLUDED.margin_type,
    margin_value = EXCLUDED.margin_value, gst_enabled = EXCLUDED.gst_enabled, gst_bps = EXCLUDED.gst_bps,
    weekend_trading = EXCLUDED.weekend_trading, updated_at = EXCLUDED.updated_at
RETURNING id, updated_at;
