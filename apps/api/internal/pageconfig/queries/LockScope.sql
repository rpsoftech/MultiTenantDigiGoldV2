-- name: LockScope :exec
-- One save at a time per tenant and scope, until the transaction ends.
SELECT pg_advisory_xact_lock(hashtextextended('config_versions:' || sqlc.arg(tenant_id)::bigint || ':' || sqlc.arg(scope)::text, 0));
