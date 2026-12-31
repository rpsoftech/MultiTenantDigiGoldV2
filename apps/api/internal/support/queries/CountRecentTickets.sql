-- name: CountRecentTickets :one
-- How many tickets the person opened since a time, and when the oldest of them was opened (for Retry-After).
SELECT count(*)::bigint AS opened, COALESCE(min(created_at), 'epoch'::timestamptz)::timestamptz AS oldest
FROM support_tickets
WHERE (customer_uuid = sqlc.arg(person_uuid)::uuid OR raised_by_staff_uuid = sqlc.arg(person_uuid)::uuid)
  AND created_at > sqlc.arg(since)::timestamptz;
