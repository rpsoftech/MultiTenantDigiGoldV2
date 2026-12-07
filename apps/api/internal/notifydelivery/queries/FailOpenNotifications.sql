-- name: FailOpenNotifications :execrows
-- Runs after the last try of an event: whatever never left the queue is failed.
UPDATE notifications
SET status = 'failed', failed_at = sqlc.arg(now)::timestamptz, updated_at = sqlc.arg(now)::timestamptz,
    last_error = COALESCE(last_error, 'retries used up')
WHERE tenant_id = sqlc.arg(tenant_id) AND event_uuid = sqlc.arg(event_uuid) AND status = 'queued';
