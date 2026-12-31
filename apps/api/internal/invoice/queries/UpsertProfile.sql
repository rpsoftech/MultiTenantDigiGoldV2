-- name: UpsertProfile :one
-- One row per tenant. Invoices copy these values when they are issued, so changing them never changes an issued document.
INSERT INTO invoice_profiles (tenant_id, legal_name, gstin, state_code, address, invoice_prefix, created_at, updated_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(legal_name), sqlc.arg(gstin), sqlc.arg(state_code), sqlc.arg(address), sqlc.arg(invoice_prefix),
    sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (tenant_id) DO UPDATE SET legal_name = EXCLUDED.legal_name, gstin = EXCLUDED.gstin, state_code = EXCLUDED.state_code,
    address = EXCLUDED.address, invoice_prefix = EXCLUDED.invoice_prefix, updated_at = EXCLUDED.updated_at
RETURNING *;
