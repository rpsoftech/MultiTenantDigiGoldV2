-- name: GetPlatformTicketForUpdate :one
SELECT * FROM support_tickets WHERE uuid = sqlc.arg(uuid)::uuid AND raised_to = 'platform' FOR UPDATE;
