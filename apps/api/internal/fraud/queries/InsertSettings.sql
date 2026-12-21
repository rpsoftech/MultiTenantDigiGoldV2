-- name: InsertSettings :one
-- Saves the next version. The caller holds the tenant's settings lock (LockSettings), so two saves cannot take one number.
INSERT INTO fraud_settings (tenant_id, version, settings, note, created_by, created_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(version), sqlc.arg(settings)::jsonb, sqlc.arg(note), sqlc.narg(created_by), sqlc.arg(now))
RETURNING id, version, created_at;
