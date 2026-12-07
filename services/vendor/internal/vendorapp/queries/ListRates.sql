-- name: ListRates :many
SELECT id, uuid::text, metal::text, rate_paise_g, as_of, published_by, created_at
FROM vendor_rates
WHERE metal = $1::metal_t AND as_of >= $2 AND as_of < $3
ORDER BY as_of DESC, id DESC LIMIT $4;
