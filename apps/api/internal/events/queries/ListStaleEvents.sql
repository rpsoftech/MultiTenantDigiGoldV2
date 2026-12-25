-- name: ListStaleEvents :many
-- Open events that are old enough and due, of every tenant (needs SetEventsScan). Oldest first.
SELECT tenant_id, uuid FROM events
WHERE processed_at IS NULL AND failed_at IS NULL
  AND created_at <= sqlc.arg(older_than)
  AND next_attempt_at <= sqlc.arg(now)
  AND (claimed_until IS NULL OR claimed_until <= sqlc.arg(now))
ORDER BY created_at
LIMIT sqlc.arg(max_rows);
