-- name: SetCreditStatus :exec
UPDATE counter_credit_requests SET status = $2 WHERE id = $1 AND status = 'pending';
