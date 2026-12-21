-- name: ResendDelivery :one
-- Puts a finished delivery back to pending for a fresh set of tries. A pending delivery is refused (it is still going).
UPDATE webhook_deliveries d SET status = 'pending', resend_count = resend_count + 1, last_error = NULL
FROM webhook_endpoints e
WHERE d.tenant_id = sqlc.arg(tenant_id) AND d.uuid = sqlc.arg(uuid)::uuid AND d.status <> 'pending'
  AND e.id = d.endpoint_id AND e.status = 'active'
RETURNING d.id, d.uuid::text AS uuid;
