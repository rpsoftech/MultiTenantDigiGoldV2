-- name: GetPricingSettings :one
SELECT metal::text, price_mode::text, COALESCE(fixed_rate_paise_g, 0), margin_type::text, margin_value,
    gst_enabled, gst_bps, weekend_trading, min_purchase_paise, max_txn_paise_no_kyc, max_txn_paise_full_kyc
FROM pricing_settings
WHERE metal = $1::metal_t;
