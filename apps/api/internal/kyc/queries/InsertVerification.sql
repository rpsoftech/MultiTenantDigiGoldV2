-- name: InsertVerification :one
-- Starts an attempt. A repeated idempotency key conflicts and returns no row; the caller then loads the first one.
INSERT INTO kyc_verifications (tenant_id, customer_id, consent_id, provider, pan_masked, idempotency_key, created_at, updated_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(customer_id), sqlc.arg(consent_id), sqlc.arg(provider), sqlc.arg(pan_masked),
        sqlc.arg(idempotency_key), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
RETURNING id, uuid::text AS uuid;
