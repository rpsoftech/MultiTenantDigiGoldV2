-- name: CountPendingExports :one
SELECT count(*)::bigint AS n FROM tenant_exports WHERE tenant_id = sqlc.arg(tenant_id) AND status = 'pending';
