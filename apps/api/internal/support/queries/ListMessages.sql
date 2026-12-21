-- name: ListMessages :many
SELECT * FROM support_ticket_messages WHERE ticket_id = sqlc.arg(ticket_id)::bigint ORDER BY id;
