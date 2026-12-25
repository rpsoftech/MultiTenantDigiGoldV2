-- name: GetSettlementByPeriod :one
SELECT id, uuid::text, period_start, period_end, order_count, total_amount_paise, generated_at
FROM vendor_settlements WHERE tenant_id = $1 AND period_start = $2 AND period_end = $3;
