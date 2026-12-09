-- name: TrimRateEvents :exec
DELETE FROM auth_rate_events
WHERE tenant_id = sqlc.arg(tenant_id) AND bucket = sqlc.arg(bucket) AND key = sqlc.arg(key)
  AND created_at <= sqlc.arg(before);
