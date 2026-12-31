-- name: CountWithdrawalAttempt :exec
UPDATE withdrawal_requests SET otp_attempts = $2, status = $3::wd_status_t
WHERE id = $1 AND status IN ('requested', 'accepted');
