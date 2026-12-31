-- name: UsePasswordReset :execrows
UPDATE staff_password_resets SET used_at = sqlc.arg(now)::timestamptz
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(id) AND used_at IS NULL;
