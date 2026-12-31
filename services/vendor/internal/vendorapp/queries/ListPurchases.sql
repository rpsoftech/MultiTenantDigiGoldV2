-- name: ListPurchases :many
SELECT p.uuid::text, p.reference, p.metal::text, p.quantity_mg, p.rate_paise_g, r.as_of, p.amount_paise,
       p.created_at, s.uuid::text
FROM vendor_purchases p JOIN vendor_rates r ON r.id = p.rate_id
LEFT JOIN vendor_settlements s ON s.id = p.settlement_id
WHERE p.tenant_id = $1
ORDER BY p.id DESC LIMIT $2;
