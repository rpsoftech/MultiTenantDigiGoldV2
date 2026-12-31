-- name: GetTicket :one
-- One ticket of the tenant of the transaction (row-level security scopes it).
SELECT * FROM support_tickets WHERE uuid = sqlc.arg(uuid)::uuid AND tenant_id = sqlc.arg(tenant_id)::bigint;
