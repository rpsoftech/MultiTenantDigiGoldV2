-- name: ListDeliveries :many
-- The delivery log of a tenant, newest first. Optionally one endpoint and one status.
SELECT d.uuid::text AS uuid, e.uuid::text AS endpoint_uuid, d.event_uuid::text AS event_uuid, d.event_type, d.status,
       d.attempts, d.resend_count, d.last_status_code, d.last_error, d.created_at, d.last_attempt_at, d.delivered_at
FROM webhook_deliveries d JOIN webhook_endpoints e ON e.id = d.endpoint_id
WHERE d.tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.narg(endpoint_uuid)::uuid IS NULL OR e.uuid = sqlc.narg(endpoint_uuid)::uuid)
  AND (sqlc.narg(status)::text IS NULL OR d.status = sqlc.narg(status)::text)
ORDER BY d.created_at DESC, d.id DESC
LIMIT sqlc.arg(max_rows);
