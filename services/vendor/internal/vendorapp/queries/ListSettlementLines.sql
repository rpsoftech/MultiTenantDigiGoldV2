-- name: ListSettlementLines :many
SELECT metal::text, order_count, quantity_mg, amount_paise
FROM vendor_settlement_lines WHERE tenant_id = $1 AND settlement_id = $2 ORDER BY metal;
