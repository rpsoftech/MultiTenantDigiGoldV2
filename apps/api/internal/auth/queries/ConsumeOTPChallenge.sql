-- name: ConsumeOTPChallenge :exec
UPDATE otp_challenges SET consumed_at = $2 WHERE id = $1;
