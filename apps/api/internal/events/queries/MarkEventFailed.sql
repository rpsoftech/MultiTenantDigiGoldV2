-- name: MarkEventFailed :execrows
UPDATE events
SET failed_at = sqlc.arg(now), claimed_until = NULL, last_error = sqlc.arg(last_error)
WHERE uuid = sqlc.arg(uuid) AND processed_at IS NULL AND failed_at IS NULL;
