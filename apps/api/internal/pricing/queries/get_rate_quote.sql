-- name: GetRateQuote :one
SELECT q.uuid::text AS uuid, q.metal::text AS metal, q.price_mode::text AS price_mode, q.base_rate_paise_g,
       q.margin_paise_g, q.gst_paise_g, q.final_rate_paise_g, q.amount_paise, q.quantity_mg, q.gst_bps,
       q.margin_type::text AS margin_type, q.margin_value, q.created_at, q.expires_at, c.uuid::text AS customer_uuid
FROM rate_quotes q
JOIN customers c ON c.id = q.customer_id
WHERE q.uuid = sqlc.arg(quote_uuid)::uuid AND q.customer_id = sqlc.arg(customer_id);
