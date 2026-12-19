-- name: ListEndpoints :many
-- Public view of the endpoints of a tenant, newest first. No sealed bytes.
SELECT uuid::text AS uuid, url, description, event_types, status, signing_hint, signing_version, rotated_at, created_at
FROM webhook_endpoints
WHERE tenant_id = sqlc.arg(tenant_id) AND status <> 'deleted'
ORDER BY created_at DESC, id DESC;
