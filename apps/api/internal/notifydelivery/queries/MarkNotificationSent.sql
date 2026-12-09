-- name: MarkNotificationSent :execrows
-- Only a queued row moves to sent: a delivery report that overtook this write is not undone. The provider is the one
-- that really carried the message, which is not the primary when the message failed over.
UPDATE notifications
SET status = 'sent', provider = sqlc.arg(provider), provider_message_id = sqlc.arg(provider_message_id), attempts = attempts + 1,
    last_error = NULL, sent_at = sqlc.arg(now)::timestamptz, updated_at = sqlc.arg(now)::timestamptz
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid) AND status = 'queued';
