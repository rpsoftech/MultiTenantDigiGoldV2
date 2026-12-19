-- name: GetDeliveryForSend :one
SELECT d.id, d.uuid::text AS uuid, d.event_uuid::text AS event_uuid, d.event_type, d.payload, d.status, d.attempts, d.created_at,
       e.id AS endpoint_id, e.uuid::text AS endpoint_uuid, e.url, e.status AS endpoint_status, e.signing_version,
       e.key_id, e.wrapped_dek, e.ciphertext
FROM webhook_deliveries d JOIN webhook_endpoints e ON e.id = d.endpoint_id
WHERE d.tenant_id = sqlc.arg(tenant_id) AND d.uuid = sqlc.arg(uuid)::uuid;
