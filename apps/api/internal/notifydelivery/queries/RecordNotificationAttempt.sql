-- name: RecordNotificationAttempt :exec
-- A try that failed and will be retried. The error text is short and never holds the message.
UPDATE notifications
SET attempts = attempts + 1, last_error = sqlc.arg(last_error)::text, updated_at = sqlc.arg(now)::timestamptz
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid) AND status = 'queued';
