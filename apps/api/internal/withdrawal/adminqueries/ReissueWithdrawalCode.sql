-- name: ReissueWithdrawalCode :exec
-- A released request starts again: a new code, a fresh time limit and no wrong codes counted. The old code is gone.
UPDATE withdrawal_requests SET otp_hash = sqlc.arg(otp_hash), otp_expires_at = sqlc.arg(expires_at), otp_attempts = 0
WHERE id = sqlc.arg(id) AND status IN ('requested', 'accepted');
