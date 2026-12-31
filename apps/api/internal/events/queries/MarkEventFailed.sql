-- name: MarkEventFailed :one
-- Locks the event. The single UPDATE decides the winner, so the lock (and the event.failed notice saved with it) happens
-- once however many workers get here. Returns no row when the event was already processed or failed.
UPDATE events
SET failed_at = sqlc.arg(now), claimed_until = NULL, last_error = sqlc.arg(last_error),
    failure_reason = sqlc.arg(failure_reason), first_failed_at = COALESCE(first_failed_at, sqlc.arg(now))
WHERE uuid = sqlc.arg(uuid) AND processed_at IS NULL AND failed_at IS NULL
RETURNING uuid, tenant_id, event_type, attempts, first_failed_at, failed_at, failure_reason;
