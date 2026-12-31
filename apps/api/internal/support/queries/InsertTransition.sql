-- name: InsertTransition :exec
INSERT INTO support_ticket_transitions (tenant_id, ticket_id, raised_to, from_status, to_status, cause, actor_type,
                                        actor_customer_id, actor_staff_id, actor_uuid, created_at)
VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(ticket_id)::bigint, sqlc.arg(raised_to)::text, sqlc.narg(from_status)::text,
        sqlc.arg(to_status)::text, sqlc.arg(cause)::text, sqlc.arg(actor_type)::text, sqlc.narg(actor_customer_id)::bigint,
        sqlc.narg(actor_staff_id)::bigint, sqlc.arg(actor_uuid)::uuid, sqlc.arg(now)::timestamptz);
