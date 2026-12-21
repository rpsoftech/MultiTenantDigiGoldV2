-- name: BoughtValueSince :one
-- What the customer paid for metal credited to the wallet (any way of buying) from a time on, in paise.
SELECT COALESCE(sum(amount_paise), 0)::bigint AS paise FROM transactions
WHERE customer_id = sqlc.arg(customer_id) AND status <> 'failed' AND quantity_mg > 0 AND type IN ('buy_online', 'buy_counter', 'sip_buy')
  AND created_at >= sqlc.arg(since) AND created_at <= sqlc.arg(until);
