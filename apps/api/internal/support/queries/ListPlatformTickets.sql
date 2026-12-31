-- name: ListPlatformTickets :many
-- Tickets raised to the platform, of every tenant, newest activity first. Platform support transactions only.
SELECT * FROM support_tickets
WHERE raised_to = 'platform'
  AND (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
  AND (sqlc.narg(tenant_uuid)::uuid IS NULL OR tenant_uuid = sqlc.narg(tenant_uuid)::uuid)
  AND (sqlc.narg(before_uuid)::uuid IS NULL OR (last_activity_at, id) < (SELECT b.last_activity_at, b.id FROM support_tickets b WHERE b.uuid = sqlc.narg(before_uuid)::uuid))
ORDER BY last_activity_at DESC, id DESC
LIMIT sqlc.arg(max_rows);
