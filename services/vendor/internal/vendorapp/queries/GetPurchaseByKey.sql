-- name: GetPurchaseByKey :one
SELECT p.uuid::text, p.request_hash, p.reference, p.metal::text, p.quantity_mg, p.rate_paise_g, r.as_of,
       p.amount_paise, p.created_at
FROM vendor_purchases p JOIN vendor_rates r ON r.id = p.rate_id
WHERE p.tenant_id = $1 AND p.idempotency_key = $2;
