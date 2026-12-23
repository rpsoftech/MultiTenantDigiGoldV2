-- name: ListDynamicQuoteIDs :many
-- Which of the given quotes of one tenant were priced dynamically, for the daily reconciliation.
SELECT id FROM rate_quotes
WHERE tenant_id = sqlc.arg(tenant_id) AND id = ANY(sqlc.arg(ids)::bigint[]) AND price_mode = 'dynamic';
