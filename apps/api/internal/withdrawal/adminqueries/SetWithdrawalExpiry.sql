-- name: SetWithdrawalExpiry :exec
-- Moves the time limit of an open request: a fraud hold lengthens it, a confirmed flag ends it early.
UPDATE withdrawal_requests SET otp_expires_at = sqlc.arg(expires_at)
WHERE id = sqlc.arg(id) AND status IN ('requested', 'accepted');
