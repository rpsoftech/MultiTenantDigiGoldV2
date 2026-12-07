-- name: InsertEvent :one
INSERT INTO events (tenant_id, event_type, payload)
VALUES (sqlc.arg(tenant_id), sqlc.arg(event_type), sqlc.arg(payload)::jsonb)
RETURNING id, uuid;
