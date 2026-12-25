-- name: ListMessagesByUUID :many
-- The messages of one ticket with the given public uuids, in the order they were written.
SELECT * FROM support_ticket_messages
WHERE ticket_id = sqlc.arg(ticket_id)::bigint AND uuid = ANY(sqlc.arg(uuids)::uuid[]) ORDER BY id;
