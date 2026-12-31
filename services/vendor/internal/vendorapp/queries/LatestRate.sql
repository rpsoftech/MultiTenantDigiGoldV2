-- name: LatestRate :one
SELECT id, uuid::text, metal::text, rate_paise_g, as_of, published_by, created_at
FROM vendor_rates WHERE metal = $1::metal_t ORDER BY as_of DESC, id DESC LIMIT 1;
