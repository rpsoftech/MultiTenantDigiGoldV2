-- name: ListTransitions :many
SELECT * FROM support_ticket_transitions WHERE ticket_id = sqlc.arg(ticket_id)::bigint ORDER BY id;
