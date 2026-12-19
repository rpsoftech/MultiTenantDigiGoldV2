-- name: RetryEventLater :execrows
UPDATE events
SET next_attempt_at = sqlc.arg(next_attempt_at), claimed_until = NULL, last_error = sqlc.arg(last_error),
    first_failed_at = COALESCE(first_failed_at, sqlc.arg(now))
WHERE uuid = sqlc.arg(uuid) AND processed_at IS NULL AND failed_at IS NULL;
