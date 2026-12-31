-- name: LockPricingSettings :exec
-- One save at a time per tenant and metal, until the transaction ends. A row lock cannot hold a row not yet made.
SELECT pg_advisory_xact_lock(hashtextextended('pricing_settings:' || sqlc.arg(tenant_id)::bigint || ':' || sqlc.arg(metal)::text, 0));
