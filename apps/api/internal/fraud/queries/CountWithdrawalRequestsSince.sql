-- name: CountWithdrawalRequestsSince :one
-- Redemption requests a customer made from a time on, whatever became of them.
SELECT count(*)::bigint AS n FROM withdrawal_requests
WHERE customer_id = sqlc.arg(customer_id) AND created_at >= sqlc.arg(since) AND created_at <= sqlc.arg(until);
