-- name: ConsumeOTPChallenge :exec
UPDATE otp_challenges SET consumed_at = sqlc.arg(consumed_at)::timestamptz WHERE id = sqlc.arg(id);
