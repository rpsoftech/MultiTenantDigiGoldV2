-- name: SetTenantStatus :execrows
UPDATE tenants SET status = sqlc.arg(status)::text::tenant_status_t, export_until = sqlc.narg(export_until)
WHERE id = sqlc.arg(id)::bigint;
