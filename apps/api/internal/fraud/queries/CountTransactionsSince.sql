-- name: CountTransactionsSince :one
-- Money movements of one customer that were not refused, from a time on (inclusive) up to a time (inclusive).
SELECT count(*)::bigint AS n FROM transactions
WHERE customer_id = sqlc.arg(customer_id) AND status <> 'failed'
  AND created_at >= sqlc.arg(since) AND created_at <= sqlc.arg(until);
