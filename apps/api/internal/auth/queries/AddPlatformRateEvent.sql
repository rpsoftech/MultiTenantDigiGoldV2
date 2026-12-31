-- name: AddPlatformRateEvent :exec
INSERT INTO platform_rate_events (bucket, key, created_at) VALUES (sqlc.arg(bucket), sqlc.arg(key), sqlc.arg(created_at));
