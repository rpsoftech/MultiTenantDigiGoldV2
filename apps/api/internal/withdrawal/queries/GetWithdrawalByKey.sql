-- name: GetWithdrawalByKey :one
SELECT w.id, w.uuid::text, c.uuid::text, wl.metal::text, w.quantity_mg, w.payout_type::text, w.status::text, w.otp_hash,
       w.otp_expires_at, w.otp_attempts, w.accepted_by_staff, w.created_at, w.accepted_at, w.completed_at,
       w.rate_paise_g, w.value_paise, COALESCE(t.note, w.payout_note), t.uuid::text, w.customer_id, c.phone, w.wallet_id, w.idempotency_key
FROM withdrawal_requests w
JOIN customers c ON c.id = w.customer_id
JOIN wallets wl ON wl.id = w.wallet_id
LEFT JOIN transactions t ON t.id = w.transaction_id
WHERE w.tenant_id = $1 AND w.idempotency_key = $2;
