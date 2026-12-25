-- name: ListSettlements :many
SELECT id, uuid::text, period_start, period_end, order_count, total_amount_paise, generated_at
FROM vendor_settlements WHERE tenant_id = $1 ORDER BY period_start DESC, id DESC LIMIT $2;
