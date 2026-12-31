-- name: GetMessageByKey :one
SELECT * FROM support_ticket_messages WHERE ticket_id = sqlc.arg(ticket_id)::bigint AND idempotency_key = sqlc.arg(idempotency_key)::text;
