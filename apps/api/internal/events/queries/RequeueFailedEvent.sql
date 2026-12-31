-- name: RequeueFailedEvent :one
-- Puts a locked event back to work by hand: it gets a fresh set of attempts. Returns no row when the event is not
-- failed. The reason of the earlier failure stays in last_error until the next try replaces it.
UPDATE events
SET failed_at = NULL, failure_reason = NULL, first_failed_at = NULL, attempts = 0,
    next_attempt_at = sqlc.arg(now), claimed_until = NULL, requeued_count = requeued_count + 1
WHERE uuid = sqlc.arg(uuid) AND failed_at IS NOT NULL
RETURNING uuid, tenant_id;
