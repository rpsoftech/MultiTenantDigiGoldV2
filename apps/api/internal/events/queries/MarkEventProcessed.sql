-- name: MarkEventProcessed :execrows
UPDATE events
SET processed_at = sqlc.arg(now), claimed_until = NULL, last_error = NULL
WHERE uuid = sqlc.arg(uuid) AND processed_at IS NULL AND failed_at IS NULL;
