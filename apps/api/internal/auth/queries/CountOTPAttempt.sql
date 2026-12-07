-- name: CountOTPAttempt :exec
UPDATE otp_challenges SET attempts = $2, consumed_at = $3 WHERE id = $1;
