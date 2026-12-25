-- 0004_pricing.sql
-- Pricing engine: per-transaction KYC limits and the full breakdown stored with a rate quote.
--
--   * pricing_settings gets two limits, in paise. A customer with no KYC may spend at most max_txn_paise_no_kyc
--     in one transaction, a fully verified customer at most max_txn_paise_full_kyc. 0 means no limit.
--   * rate_quotes records what was quoted: the amount, the metal quantity, the GST rate and the margin applied,
--     so a quote can be explained later without the settings it was priced from.

ALTER TABLE pricing_settings
    ADD COLUMN max_txn_paise_no_kyc   bigint NOT NULL DEFAULT 5000000,   -- Rs 50,000
    ADD COLUMN max_txn_paise_full_kyc bigint NOT NULL DEFAULT 20000000,  -- Rs 2,00,000
    ADD CONSTRAINT pricing_settings_nonnegative CHECK (
        margin_value >= 0 AND min_purchase_paise >= 0
        AND max_txn_paise_no_kyc >= 0 AND max_txn_paise_full_kyc >= 0
        AND COALESCE(fixed_rate_paise_g, 1) > 0 AND COALESCE(sell_rate_paise_g, 0) >= 0),
    ADD CONSTRAINT pricing_settings_gst_bps CHECK (gst_bps BETWEEN 0 AND 10000),
    ADD CONSTRAINT pricing_settings_percent_margin CHECK (margin_type <> 'percent' OR margin_value <= 100000);

ALTER TABLE rate_quotes
    ADD COLUMN amount_paise    bigint  NOT NULL DEFAULT 0,  -- what the customer pays, GST included
    ADD COLUMN quantity_mg     bigint  NOT NULL DEFAULT 0,  -- metal credited
    ADD COLUMN gst_bps         integer NOT NULL DEFAULT 0,
    ADD COLUMN margin_type     margin_type_t NOT NULL DEFAULT 'none',
    ADD COLUMN margin_value    bigint  NOT NULL DEFAULT 0;
ALTER TABLE rate_quotes
    ALTER COLUMN amount_paise DROP DEFAULT,
    ALTER COLUMN quantity_mg DROP DEFAULT,
    ADD CONSTRAINT rate_quotes_positive CHECK (
        amount_paise > 0 AND quantity_mg > 0 AND final_rate_paise_g > 0
        AND base_rate_paise_g > 0 AND margin_paise_g >= 0 AND gst_paise_g >= 0),
    ADD CONSTRAINT rate_quotes_final_adds_up CHECK (
        final_rate_paise_g = base_rate_paise_g + margin_paise_g + gst_paise_g),
    -- 2 to 3 minute lock
    ADD CONSTRAINT rate_quotes_ttl CHECK (
        expires_at >= created_at + interval '2 minutes' AND expires_at <= created_at + interval '3 minutes');
