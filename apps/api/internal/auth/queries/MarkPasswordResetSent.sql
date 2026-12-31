-- name: MarkPasswordResetSent :exec
UPDATE staff_password_resets SET sent_at = sqlc.arg(now)::timestamptz
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(id);
