-- name: ExpireExport :execrows
UPDATE tenant_exports SET status = 'expired' WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND status = 'completed';
