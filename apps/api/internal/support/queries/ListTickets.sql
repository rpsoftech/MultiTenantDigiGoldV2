-- name: ListTickets :many
-- Tickets of one tenant, newest activity first. Each filter is optional. The cursor is the uuid of the last row of
-- the previous page; an unknown one (or one the caller cannot see) matches nothing.
SELECT * FROM support_tickets
WHERE tenant_id = sqlc.arg(tenant_id)::bigint
  AND (sqlc.narg(raised_to)::text IS NULL OR raised_to = sqlc.narg(raised_to)::text)
  AND (sqlc.narg(customer_id)::bigint IS NULL OR customer_id = sqlc.narg(customer_id)::bigint)
  AND (sqlc.narg(staff_id)::bigint IS NULL OR raised_by_staff_id = sqlc.narg(staff_id)::bigint)
  AND (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
  AND (sqlc.narg(before_uuid)::uuid IS NULL OR (last_activity_at, id) < (SELECT b.last_activity_at, b.id FROM support_tickets b WHERE b.uuid = sqlc.narg(before_uuid)::uuid))
ORDER BY last_activity_at DESC, id DESC
LIMIT sqlc.arg(max_rows);
