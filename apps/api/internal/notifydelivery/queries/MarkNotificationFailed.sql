-- name: MarkNotificationFailed :exec
-- A try that no retry can fix. The provider is the one that gave the answer, which is not the primary after a failover.
UPDATE notifications
SET status = 'failed', provider = sqlc.arg(provider), attempts = attempts + 1, last_error = sqlc.arg(last_error)::text,
    failed_at = sqlc.arg(now)::timestamptz, updated_at = sqlc.arg(now)::timestamptz
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid) AND status = 'queued';
