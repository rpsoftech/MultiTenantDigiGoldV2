-- name: RetireOTPChallenges :exec
UPDATE otp_challenges SET consumed_at = $3 WHERE tenant_id = $1 AND phone = $2 AND consumed_at IS NULL;
