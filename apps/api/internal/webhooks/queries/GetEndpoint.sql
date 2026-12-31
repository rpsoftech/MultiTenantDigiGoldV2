-- name: GetEndpoint :one
SELECT id, uuid::text AS uuid, url, description, event_types, status, signing_hint, signing_version, rotated_at, created_at
FROM webhook_endpoints
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)::uuid AND status <> 'deleted';
