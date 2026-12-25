-- name: GetEscalationOf :one
-- The platform ticket made by escalating a customer ticket, when there is one.
SELECT * FROM support_tickets WHERE escalated_from_id = sqlc.arg(source_id)::bigint AND tenant_id = sqlc.arg(tenant_id)::bigint;
