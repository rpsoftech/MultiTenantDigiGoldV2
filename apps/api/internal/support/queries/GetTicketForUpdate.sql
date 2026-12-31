-- name: GetTicketForUpdate :one
-- Locks one ticket of the tenant so that a status change and a reply never race.
SELECT * FROM support_tickets WHERE uuid = sqlc.arg(uuid)::uuid AND tenant_id = sqlc.arg(tenant_id)::bigint FOR UPDATE;
