-- name: CompleteWithdrawal :exec
UPDATE withdrawal_requests
SET status = 'completed', transaction_id = $2, completed_at = $3, payout_note = NULLIF($4::text, '')
WHERE id = $1 AND status = 'accepted';
