-- name: InsertRate :one
INSERT INTO vendor_rates (metal, rate_paise_g, as_of, published_by)
VALUES ($1::metal_t, $2, $3, $4)
RETURNING id, uuid::text, metal::text, rate_paise_g, as_of, published_by, created_at;
