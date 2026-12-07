-- name: ListSettlementLinesByIDs :many
SELECT settlement_id, metal::text, order_count, quantity_mg, amount_paise
FROM vendor_settlement_lines
WHERE tenant_id = $1 AND settlement_id = ANY($2::bigint[])
ORDER BY settlement_id, metal;
