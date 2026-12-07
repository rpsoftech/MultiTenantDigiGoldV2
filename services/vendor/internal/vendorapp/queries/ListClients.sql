-- name: ListClients :many
SELECT uuid::text, key_id, label, active, created_at, revoked_at
FROM vendor_clients WHERE tenant_id = $1 ORDER BY id DESC;
