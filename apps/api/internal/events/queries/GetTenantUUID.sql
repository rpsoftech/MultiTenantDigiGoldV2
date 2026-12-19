-- name: GetTenantUUID :one
-- The public id of the tenant, for the event.failed notice. Internal ids never leave the server.
SELECT uuid::text FROM tenants WHERE id = sqlc.arg(id);
