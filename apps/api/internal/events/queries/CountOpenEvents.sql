-- name: CountOpenEvents :one
-- The due, open events of every tenant and how long the longest waiting one has been due (needs SetEventsScan). An
-- event that waits out a retry delay is not behind, so it is not counted. Counts only, no tenant's data.
SELECT count(*)::bigint AS open_events,
       GREATEST(COALESCE(EXTRACT(EPOCH FROM (sqlc.arg(now)::timestamptz - min(next_attempt_at))), 0), 0)::bigint AS oldest_seconds
FROM events
WHERE processed_at IS NULL AND failed_at IS NULL AND next_attempt_at <= sqlc.arg(now)::timestamptz;
