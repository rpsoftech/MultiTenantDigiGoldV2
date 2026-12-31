-- name: LockExports :exec
-- Serialises the requests of one tenant for the length of the transaction, so the cap on pending exports holds when
-- two requests arrive together. A lock on the tenant id only: it never blocks another tenant.
SELECT pg_advisory_xact_lock(hashtextextended('tenant_exports', sqlc.arg(tenant_id)::bigint));
