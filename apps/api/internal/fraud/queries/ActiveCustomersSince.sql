-- name: ActiveCustomersSince :many
-- Customers of the tenant that made a money movement from a time on. The velocity scan looks at these only, a page at a time: after_id is the last id of the page before.
SELECT DISTINCT c.id, c.uuid::text AS uuid FROM customers c
JOIN transactions t ON t.customer_id = c.id
WHERE t.created_at >= sqlc.arg(since) AND t.status <> 'failed' AND c.id > sqlc.arg(after_id)::bigint
ORDER BY c.id
LIMIT sqlc.arg(max_rows);
