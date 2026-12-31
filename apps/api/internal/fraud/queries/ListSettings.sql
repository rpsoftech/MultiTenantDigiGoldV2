-- name: ListSettings :many
SELECT version, settings, note, created_by, created_at FROM fraud_settings
WHERE tenant_id = sqlc.arg(tenant_id) ORDER BY version DESC LIMIT sqlc.arg(max_rows);
