-- name: TrimPasswordResets :exec
DELETE FROM staff_password_resets
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND created_at < sqlc.arg(before)::timestamptz;
