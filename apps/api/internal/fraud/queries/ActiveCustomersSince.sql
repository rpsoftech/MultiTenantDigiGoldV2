-- name: ActiveCustomersSince :many
-- Customers of the tenant that made a money movement from a time on. The velocity scan looks at these only.
SELECT DISTINCT c.id, c.uuid::text AS uuid FROM customers c
JOIN transactions t ON t.customer_id = c.id
WHERE t.created_at >= sqlc.arg(since) AND t.status <> 'failed'
ORDER BY c.id
LIMIT sqlc.arg(max_rows);
