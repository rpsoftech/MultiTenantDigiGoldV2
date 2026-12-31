-- name: ClaimOrder :one
-- Takes a due order for one try. Only one worker can win.
UPDATE vendor_orders SET attempts = attempts + 1, lease_until = sqlc.arg(lease_until)::timestamptz, updated_at = sqlc.arg(now)::timestamptz
WHERE uuid = sqlc.arg(uuid)::uuid AND tenant_id = sqlc.arg(tenant_id) AND status = 'pending'
  AND next_attempt_at <= sqlc.arg(now)::timestamptz AND (lease_until IS NULL OR lease_until <= sqlc.arg(now)::timestamptz)
RETURNING id, uuid::text AS uuid, transaction_uuid::text AS transaction_uuid, metal, quantity_mg, attempts, created_at,
    (delay_audited_at IS NOT NULL)::boolean AS delay_audited;
