-- name: SetTenantBilling :execrows
UPDATE tenants SET billing_model = sqlc.arg(billing_model) WHERE id = sqlc.arg(id)::bigint;
