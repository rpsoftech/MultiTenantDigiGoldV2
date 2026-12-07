-- name: InsertAuditLog :exec
INSERT INTO audit_logs (tenant_id, actor_type, actor_id, action, entity, entity_id, ip, detail, created_at)
VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(actor_type), sqlc.narg(actor_id), sqlc.arg(action), sqlc.narg(entity),
        sqlc.narg(entity_id), NULLIF(sqlc.arg(ip)::text, '')::inet, sqlc.arg(detail)::jsonb, sqlc.arg(created_at));
