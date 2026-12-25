-- name: ConfirmStaffTOTP :execrows
UPDATE staff_totp SET confirmed_at = sqlc.arg(now)::timestamptz, last_step = sqlc.arg(step)::bigint
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND staff_id = sqlc.arg(staff_id)::bigint AND confirmed_at IS NULL;
