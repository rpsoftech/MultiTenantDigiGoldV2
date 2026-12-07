-- name: GetPricingSettings :one
SELECT metal::text AS metal, price_mode::text AS price_mode, COALESCE(fixed_rate_paise_g, 0)::bigint AS fixed_rate_paise_g,
    margin_type::text AS margin_type, margin_value, gst_enabled, gst_bps, weekend_trading, min_purchase_paise,
    max_txn_paise_no_kyc, max_txn_paise_full_kyc
FROM pricing_settings
WHERE metal = sqlc.arg(metal)::metal_t;
