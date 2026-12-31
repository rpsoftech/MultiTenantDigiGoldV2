-- name: GetDeliveryByUUID :one
SELECT d.uuid::text AS uuid, e.uuid::text AS endpoint_uuid, d.event_uuid::text AS event_uuid, d.event_type, d.status,
       d.attempts, d.resend_count, d.last_status_code, d.last_error, d.created_at, d.last_attempt_at, d.delivered_at
FROM webhook_deliveries d JOIN webhook_endpoints e ON e.id = d.endpoint_id
WHERE d.tenant_id = sqlc.arg(tenant_id) AND d.uuid = sqlc.arg(uuid)::uuid;
