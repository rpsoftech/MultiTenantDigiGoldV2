-- name: InsertPlatformAuditLog :exec
-- tenant_id 0 is an event of the platform itself.
INSERT INTO audit_logs (tenant_id, actor_type, actor_id, impersonated_tenant_id, action, entity, entity_id, ip, detail, created_at)
VALUES (NULLIF(sqlc.arg(tenant_id)::bigint, 0), sqlc.arg(actor_type), sqlc.narg(actor_id), sqlc.narg(impersonated_tenant_id),
        sqlc.arg(action), sqlc.narg(entity), sqlc.narg(entity_id), NULLIF(sqlc.arg(ip)::text, '')::inet,
        sqlc.arg(detail)::jsonb, sqlc.arg(created_at));
