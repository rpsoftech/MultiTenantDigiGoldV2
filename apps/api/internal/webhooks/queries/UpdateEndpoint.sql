-- name: UpdateEndpoint :one
-- Changes what the caller sent; a field left out (NULL) stays as it is.
UPDATE webhook_endpoints SET
    url = coalesce(sqlc.narg(url)::text, url),
    description = coalesce(sqlc.narg(description)::text, description),
    event_types = coalesce(sqlc.narg(event_types)::text[], event_types),
    status = coalesce(sqlc.narg(status)::text, status),
    updated_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)::uuid AND status <> 'deleted'
RETURNING id, uuid::text AS uuid, url, description, event_types, status, signing_hint, signing_version, rotated_at, created_at;
