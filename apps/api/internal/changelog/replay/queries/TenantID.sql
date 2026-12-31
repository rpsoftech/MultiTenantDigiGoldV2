-- name: TenantID :one
SELECT changelog.tenant_id($1::uuid);
