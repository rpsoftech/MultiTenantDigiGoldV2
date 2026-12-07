-- name: ClaimPurchases :execrows
UPDATE vendor_purchases SET settlement_id = $2
WHERE tenant_id = $1 AND settlement_id IS NULL
  AND created_at >= ($3::date::timestamp AT TIME ZONE 'Asia/Kolkata')
  AND created_at <  ($4::date::timestamp AT TIME ZONE 'Asia/Kolkata');
