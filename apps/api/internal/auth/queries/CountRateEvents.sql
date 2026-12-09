-- name: CountRateEvents :one
-- oldest is the epoch when there are no events, so check n before using it.
SELECT count(*) AS n, COALESCE(min(created_at), 'epoch'::timestamptz)::timestamptz AS oldest
FROM auth_rate_events
WHERE tenant_id = sqlc.arg(tenant_id) AND bucket = sqlc.arg(bucket) AND key = sqlc.arg(key)
  AND created_at > sqlc.arg(since);
