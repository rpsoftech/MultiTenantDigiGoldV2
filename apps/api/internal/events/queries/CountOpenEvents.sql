-- name: CountOpenEvents :one
-- The open events of every tenant and the age of the oldest (needs SetEventsScan). Counts only, no tenant's data.
SELECT count(*)::bigint AS open_events,
       GREATEST(COALESCE(EXTRACT(EPOCH FROM (sqlc.arg(now)::timestamptz - min(created_at))), 0), 0)::bigint AS oldest_seconds
FROM events
WHERE processed_at IS NULL AND failed_at IS NULL;
