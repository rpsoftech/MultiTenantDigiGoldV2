-- name: CancelCounterCredit :execrows
-- A counter credit whose code could not be delivered is cancelled, so it cannot linger.
UPDATE counter_credit_requests SET status = 'cancelled'
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid) AND status = 'pending';
