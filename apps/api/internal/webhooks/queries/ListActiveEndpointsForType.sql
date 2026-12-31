-- name: ListActiveEndpointsForType :many
-- The endpoints that take an event type: active, and either subscribed to all types (empty list) or to this one.
SELECT id FROM webhook_endpoints
WHERE tenant_id = sqlc.arg(tenant_id) AND status = 'active'
  AND (cardinality(event_types) = 0 OR sqlc.arg(event_type)::text = ANY (event_types))
ORDER BY id;
