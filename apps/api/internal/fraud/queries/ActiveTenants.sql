-- name: SetFraudScan :exec
-- Opens the read of the tenant list for the scan job. is_local = true: it dies with the transaction.
SELECT set_config('app.fraud_scan', 'on', true);

-- name: ActiveTenantIDs :many
-- Every active tenant (needs SetFraudScan).
SELECT id FROM tenants WHERE status = 'active' ORDER BY id;
