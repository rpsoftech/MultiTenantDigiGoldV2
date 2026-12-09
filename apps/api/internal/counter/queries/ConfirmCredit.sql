-- name: ConfirmCredit :exec
UPDATE counter_credit_requests SET status = 'confirmed', transaction_id = $2, confirmed_at = $3
WHERE id = $1 AND status = 'pending';
