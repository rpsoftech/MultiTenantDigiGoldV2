-- name: GetQuoteForRun :one
-- The internal id the ledger needs for a quote the pricing engine locked for this customer.
SELECT id FROM rate_quotes WHERE uuid = sqlc.arg(uuid)::uuid AND customer_id = sqlc.arg(customer_id);
