-- name: FindNotificationByProviderMessage :one
-- Needs SetNotifyLookup first. Reads only what is needed to continue in a normal tenant transaction.
SELECT tenant_id, uuid
FROM notifications
WHERE provider = sqlc.arg(provider) AND provider_message_id = sqlc.arg(provider_message_id);
