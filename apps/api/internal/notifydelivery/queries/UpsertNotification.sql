-- name: UpsertNotification :one
-- One row per (event, channel). A second delivery of the same event gets the same row back, with the status it has
-- reached, so a message that was sent is not sent again. The no-op update is what makes RETURNING work on conflict.
INSERT INTO notifications (tenant_id, customer_id, event_uuid, kind, channel, provider, recipient_masked)
VALUES (sqlc.arg(tenant_id), sqlc.arg(customer_id), sqlc.arg(event_uuid), sqlc.arg(kind), sqlc.arg(channel),
        sqlc.arg(provider), sqlc.arg(recipient_masked))
ON CONFLICT (tenant_id, event_uuid, channel) DO UPDATE SET updated_at = notifications.updated_at
RETURNING uuid, status, attempts;
