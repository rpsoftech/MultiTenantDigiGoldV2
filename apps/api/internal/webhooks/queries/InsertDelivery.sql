-- name: InsertDelivery :one
-- One delivery per endpoint and source event. A second insert for the same pair changes nothing and returns no row.
INSERT INTO webhook_deliveries (tenant_id, endpoint_id, event_uuid, event_type, payload, created_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(endpoint_id), sqlc.arg(event_uuid)::uuid, sqlc.arg(event_type), sqlc.arg(payload)::jsonb, sqlc.arg(now))
ON CONFLICT (endpoint_id, event_uuid) DO NOTHING
RETURNING uuid::text AS uuid;
