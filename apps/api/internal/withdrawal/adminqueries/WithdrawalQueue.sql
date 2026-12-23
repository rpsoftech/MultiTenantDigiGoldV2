-- name: WithdrawalQueue :many
-- Requests still waiting at the counter, the oldest first. An expired one is not waiting any more.
SELECT w.uuid::text AS uuid, w.status::text AS status, wl.metal::text AS metal, w.quantity_mg,
       w.payout_type::text AS payout_type, c.uuid::text AS customer_uuid,
       trim(concat_ws(' ', c.first_name, c.last_name))::text AS customer_name, c.phone AS customer_phone,
       w.created_at, w.otp_expires_at, w.accepted_at
FROM withdrawal_requests w
JOIN customers c ON c.id = w.customer_id
JOIN wallets wl ON wl.id = w.wallet_id
WHERE w.status IN ('requested', 'accepted') AND w.otp_expires_at > sqlc.arg(now)::timestamptz
ORDER BY w.created_at, w.id
LIMIT sqlc.arg(max_rows);
