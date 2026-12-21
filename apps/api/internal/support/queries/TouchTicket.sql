-- name: TouchTicket :exec
UPDATE support_tickets SET updated_at = sqlc.arg(now)::timestamptz, last_activity_at = sqlc.arg(now)::timestamptz WHERE id = sqlc.arg(id)::bigint;
