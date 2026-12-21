-- name: DueForExpiry :many
SELECT * FROM tenant_exports
WHERE tenant_id = sqlc.arg(tenant_id) AND status = 'completed' AND expires_at <= sqlc.arg(now) ORDER BY id LIMIT sqlc.arg(max_rows);
