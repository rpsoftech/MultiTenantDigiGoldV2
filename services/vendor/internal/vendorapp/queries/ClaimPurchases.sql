-- name: ClaimPurchases :execrows
UPDATE vendor_purchases SET settlement_id = $2
WHERE tenant_id = $1 AND settlement_id IS NULL
  AND (created_at AT TIME ZONE 'Asia/Kolkata')::date >= $3::date
  AND (created_at AT TIME ZONE 'Asia/Kolkata')::date < $4::date;
