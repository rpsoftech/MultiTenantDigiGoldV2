-- name: AddRateEvent :exec
INSERT INTO auth_rate_events (tenant_id, bucket, key, created_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(bucket), sqlc.arg(key), sqlc.arg(created_at));
