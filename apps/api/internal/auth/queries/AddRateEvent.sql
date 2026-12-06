-- name: AddRateEvent :exec
INSERT INTO auth_rate_events (tenant_id, bucket, key, created_at) VALUES ($1, $2, $3, $4);
