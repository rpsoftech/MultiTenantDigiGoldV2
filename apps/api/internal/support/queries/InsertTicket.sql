-- name: InsertTicket :one
-- Opens a ticket. A second call with the same key of the same tenant inserts nothing and returns no row.
INSERT INTO support_tickets (tenant_id, tenant_uuid, customer_id, customer_uuid, raised_to, raised_by_staff_id, raised_by_staff_uuid,
                             escalated_from_id, escalated_from_uuid, subject, status, idempotency_key, created_at, updated_at, last_activity_at)
SELECT sqlc.arg(tenant_id)::bigint, t.uuid, sqlc.narg(customer_id)::bigint, sqlc.narg(customer_uuid)::uuid, sqlc.arg(raised_to)::text,
       sqlc.narg(raised_by_staff_id)::bigint, sqlc.narg(raised_by_staff_uuid)::uuid, sqlc.narg(escalated_from_id)::bigint, sqlc.narg(escalated_from_uuid)::uuid,
       sqlc.arg(subject)::text, 'open', sqlc.arg(idempotency_key)::text, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz,
       sqlc.arg(now)::timestamptz
FROM tenants t WHERE t.id = sqlc.arg(tenant_id)::bigint
ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
RETURNING *;
