-- name: ListDeliveryAttempts :many
SELECT a.attempt_no, a.started_at, a.duration_ms, a.status_code, a.error
FROM webhook_delivery_attempts a JOIN webhook_deliveries d ON d.id = a.delivery_id
WHERE a.tenant_id = sqlc.arg(tenant_id) AND d.uuid = sqlc.arg(uuid)::uuid
ORDER BY a.attempt_no DESC
LIMIT 100;
