-- name: GetRateQuote :one
SELECT q.uuid::text, q.metal::text, q.price_mode::text, q.base_rate_paise_g, q.margin_paise_g,
       q.gst_paise_g, q.final_rate_paise_g, q.amount_paise, q.quantity_mg, q.gst_bps,
       q.margin_type::text, q.margin_value, q.created_at, q.expires_at, c.uuid::text
FROM rate_quotes q
JOIN customers c ON c.id = q.customer_id
WHERE q.uuid = $1::uuid AND q.customer_id = $2;
