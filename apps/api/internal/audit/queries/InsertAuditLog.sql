-- name: InsertAuditLog :exec
INSERT INTO audit_logs (tenant_id, actor_type, actor_id, action, entity, entity_id, ip, detail, created_at)
VALUES ($1, $2, $3, $4, NULLIF($5::text, ''), $6, NULLIF($7::text, '')::inet, $8, $9);
