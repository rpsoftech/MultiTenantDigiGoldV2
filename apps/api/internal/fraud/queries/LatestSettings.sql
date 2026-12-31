-- name: LatestSettings :one
SELECT version, settings, note, created_at FROM fraud_settings
WHERE tenant_id = sqlc.arg(tenant_id) ORDER BY version DESC LIMIT 1;
