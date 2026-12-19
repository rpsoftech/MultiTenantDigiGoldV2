-- name: CompleteWithdrawal :exec
UPDATE withdrawal_requests
SET status = 'completed', transaction_id = $2, completed_at = $3, rate_paise_g = $4, value_paise = $5, payout_note = NULLIF($6::text, '')
WHERE id = $1 AND status = 'accepted';
