-- name: InsertExport :one
-- Registers an export. A repeat of the same idempotency key inserts nothing and returns no row.
INSERT INTO tenant_exports (tenant_id, kind, export_date, idempotency_key, requested_by, created_at, expires_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(kind), sqlc.arg(export_date), sqlc.arg(idempotency_key), sqlc.narg(requested_by),
    sqlc.arg(created_at), sqlc.arg(expires_at))
ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
RETURNING *;
