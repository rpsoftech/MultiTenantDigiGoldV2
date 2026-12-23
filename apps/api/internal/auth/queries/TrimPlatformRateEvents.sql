-- name: TrimPlatformRateEvents :exec
DELETE FROM platform_rate_events WHERE bucket = sqlc.arg(bucket) AND key = sqlc.arg(key) AND created_at <= sqlc.arg(before);
