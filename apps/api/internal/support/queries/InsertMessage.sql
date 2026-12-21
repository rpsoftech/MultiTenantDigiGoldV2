-- name: InsertMessage :one
-- Appends a message. A second call with the same key on the same ticket inserts nothing and returns no row.
INSERT INTO support_ticket_messages (tenant_id, ticket_id, raised_to, author_type, author_customer_id, author_staff_id, author_uuid,
                                     body, copied, idempotency_key, created_at)
VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(ticket_id)::bigint, sqlc.arg(raised_to)::text, sqlc.arg(author_type)::text,
        sqlc.narg(author_customer_id)::bigint, sqlc.narg(author_staff_id)::bigint, sqlc.arg(author_uuid)::uuid,
        sqlc.arg(body)::text, sqlc.arg(copied)::boolean, sqlc.arg(idempotency_key)::text, sqlc.arg(now)::timestamptz)
ON CONFLICT (ticket_id, idempotency_key) DO NOTHING
RETURNING *;
