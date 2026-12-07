-- name: AcceptWithdrawal :exec
UPDATE withdrawal_requests SET status = 'accepted', accepted_by_staff = $2, accepted_at = $3
WHERE id = $1 AND status = 'requested';
