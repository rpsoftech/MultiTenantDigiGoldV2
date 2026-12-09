-- name: CountCreditAttempt :exec
UPDATE counter_credit_requests SET otp_attempts = $2, status = $3 WHERE id = $1 AND status = 'pending';
