-- name: RetireOTPChallenges :exec
UPDATE otp_challenges SET consumed_at = sqlc.arg(now)::timestamptz
WHERE tenant_id = sqlc.arg(tenant_id) AND phone = sqlc.arg(phone) AND consumed_at IS NULL;
