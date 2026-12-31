-- name: GetTicketByKey :one
SELECT * FROM support_tickets WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND idempotency_key = sqlc.arg(idempotency_key)::text;
