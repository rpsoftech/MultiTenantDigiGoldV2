-- name: MoveTicket :one
-- Changes the status when the ticket is still in the status the caller saw. No row means someone else moved it first.
UPDATE support_tickets
SET status = sqlc.arg(to_status)::text, updated_at = sqlc.arg(now)::timestamptz, last_activity_at = sqlc.arg(now)::timestamptz,
    resolved_at = CASE WHEN sqlc.arg(to_status)::text = 'resolved' THEN sqlc.arg(now)::timestamptz
                       WHEN sqlc.arg(to_status)::text = 'closed' THEN resolved_at ELSE NULL END,
    closed_at   = CASE WHEN sqlc.arg(to_status)::text = 'closed' THEN sqlc.arg(now)::timestamptz ELSE NULL END,
    reopen_count = reopen_count + CASE WHEN status = 'resolved' AND sqlc.arg(to_status)::text = 'open' THEN 1 ELSE 0 END
WHERE id = sqlc.arg(id)::bigint AND status = sqlc.arg(from_status)::text
RETURNING *;
