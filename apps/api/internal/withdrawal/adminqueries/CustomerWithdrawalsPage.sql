-- name: CustomerWithdrawalsPage :many
-- One page of a customer's redemption requests as the shop reads them, newest first. A request whose time ran out
-- reads as expired even before anything closed it.
SELECT w.uuid::text AS uuid, wl.metal::text AS metal, w.quantity_mg, w.payout_type::text AS payout_type,
       (CASE WHEN w.status IN ('requested', 'accepted') AND w.otp_expires_at <= sqlc.arg(now)::timestamptz THEN 'expired'
             ELSE w.status::text END)::text AS status,
       w.created_at, w.completed_at
FROM withdrawal_requests w
JOIN wallets wl ON wl.id = w.wallet_id
WHERE w.tenant_id = sqlc.arg(tenant_id)::bigint AND w.customer_id = sqlc.arg(customer_id)::bigint
  AND (w.created_at, w.uuid) < (sqlc.arg(after_at)::timestamptz, sqlc.arg(after_uuid)::uuid)
ORDER BY w.created_at DESC, w.uuid DESC
LIMIT sqlc.arg(max_rows);
