-- name: MarkNotificationFailed :exec
-- A try that no retry can fix.
UPDATE notifications
SET status = 'failed', attempts = attempts + 1, last_error = sqlc.arg(last_error)::text,
    failed_at = sqlc.arg(now)::timestamptz, updated_at = sqlc.arg(now)::timestamptz
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid) AND status = 'queued';
