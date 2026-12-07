-- name: TrimRateEvents :exec
DELETE FROM auth_rate_events WHERE tenant_id = $1 AND bucket = $2 AND key = $3 AND created_at <= $4;
