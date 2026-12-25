-- name: LockSettings :exec
-- Serialises the saves of one tenant's limits: a transaction level advisory lock keyed by the tenant.
SELECT pg_advisory_xact_lock(hashtextextended('fraud_settings:' || sqlc.arg(tenant_id)::bigint::text, 0));
