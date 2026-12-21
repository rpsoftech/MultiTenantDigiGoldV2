-- name: GetProfile :one
SELECT * FROM invoice_profiles WHERE tenant_id = sqlc.arg(tenant_id);
