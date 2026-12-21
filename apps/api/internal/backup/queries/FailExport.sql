-- name: FailExport :execrows
UPDATE tenant_exports SET status = 'failed', failure_code = sqlc.arg(failure_code)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND status = 'pending';
