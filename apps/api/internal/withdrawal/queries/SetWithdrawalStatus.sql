-- name: SetWithdrawalStatus :exec
UPDATE withdrawal_requests SET status = $2::wd_status_t
WHERE id = $1 AND status IN ('requested', 'accepted');
