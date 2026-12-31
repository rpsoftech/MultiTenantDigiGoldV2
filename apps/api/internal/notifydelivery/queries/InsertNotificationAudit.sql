-- name: InsertNotificationAudit :exec
INSERT INTO audit_logs (tenant_id, actor_type, action, entity, detail)
VALUES (sqlc.arg(tenant_id), 'system', sqlc.arg(action), sqlc.arg(entity), sqlc.arg(detail)::jsonb);
