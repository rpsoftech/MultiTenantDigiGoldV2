-- name: GetEvent :one
SELECT id, uuid, tenant_id, event_type, payload, attempts, created_at, processed_at, failed_at, last_error
FROM events WHERE uuid = sqlc.arg(uuid);
