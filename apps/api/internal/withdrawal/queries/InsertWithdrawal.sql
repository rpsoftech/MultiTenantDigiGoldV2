-- name: InsertWithdrawal :one
INSERT INTO withdrawal_requests (uuid, tenant_id, customer_id, wallet_id, quantity_mg, payout_type, otp_hash,
    otp_expires_at, idempotency_key, created_at)
VALUES ($1::uuid, $2, $3, $4, $5, $6::payout_type_t, $7, $8, $9, $10)
ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
RETURNING id;
