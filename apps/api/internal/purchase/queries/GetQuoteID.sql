-- name: GetQuoteID :one
SELECT id FROM rate_quotes WHERE uuid = sqlc.arg(uuid) AND customer_id = sqlc.arg(customer_id);
