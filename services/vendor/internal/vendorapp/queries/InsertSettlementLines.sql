-- name: InsertSettlementLines :exec
INSERT INTO vendor_settlement_lines (tenant_id, settlement_id, metal, order_count, quantity_mg, amount_paise)
SELECT tenant_id, settlement_id, metal, count(*), sum(quantity_mg), sum(amount_paise)
FROM vendor_purchases WHERE tenant_id = $1 AND settlement_id = $2 GROUP BY tenant_id, settlement_id, metal;
