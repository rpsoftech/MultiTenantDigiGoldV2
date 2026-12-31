-- name: GetTenantByUUID :one
-- Visible through the uuid_lookup policy, for this one uuid only.
SELECT id, uuid::text AS uuid, name, status::text AS status, export_until
FROM tenants WHERE uuid = sqlc.arg(uuid)::text::uuid;
