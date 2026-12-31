-- name: CountRecentMessages :one
-- How many messages the person wrote since a time, and when the oldest of them was written (for Retry-After).
-- Copied messages (an escalation) were written by the customer, not by the person who copied them.
SELECT count(*)::bigint AS written, COALESCE(min(created_at), 'epoch'::timestamptz)::timestamptz AS oldest
FROM support_ticket_messages
WHERE author_uuid = sqlc.arg(person_uuid)::uuid AND copied = false AND created_at > sqlc.arg(since)::timestamptz;
