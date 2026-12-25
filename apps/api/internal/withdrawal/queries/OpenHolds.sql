-- name: OpenHolds :one
SELECT COALESCE(SUM(quantity_mg), 0)::bigint
FROM withdrawal_requests
WHERE wallet_id = $1 AND status IN ('requested', 'accepted') AND otp_expires_at > $2;
