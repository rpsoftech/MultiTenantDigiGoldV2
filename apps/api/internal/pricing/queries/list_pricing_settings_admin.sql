-- name: ListPricingSettingsAdmin :many
SELECT id, metal::text AS metal, price_mode::text AS price_mode,
    COALESCE(fixed_rate_paise_g, 0)::bigint AS fixed_rate_paise_g, margin_type::text AS margin_type, margin_value,
    gst_enabled, gst_bps, weekend_trading, updated_at
FROM pricing_settings
WHERE tenant_id = sqlc.arg(tenant_id)
ORDER BY metal;
