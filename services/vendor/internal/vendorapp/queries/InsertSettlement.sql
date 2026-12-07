-- name: InsertSettlement :one
INSERT INTO vendor_settlements (tenant_id, period_start, period_end, order_count, total_amount_paise)
SELECT $1, $2::date, $3::date, count(*), COALESCE(sum(amount_paise), 0)
FROM vendor_purchases
WHERE tenant_id = $1 AND settlement_id IS NULL
  AND (created_at AT TIME ZONE 'Asia/Kolkata')::date >= $2::date
  AND (created_at AT TIME ZONE 'Asia/Kolkata')::date < $3::date
ON CONFLICT (tenant_id, period_start, period_end) DO NOTHING
RETURNING id, uuid::text, period_start, period_end, order_count, total_amount_paise, generated_at;
