-- name: CountPlatformRateEvents :one
SELECT count(*) AS n, COALESCE(min(created_at), 'epoch'::timestamptz)::timestamptz AS oldest
FROM platform_rate_events
WHERE bucket = sqlc.arg(bucket) AND key = sqlc.arg(key) AND created_at > sqlc.arg(since);
