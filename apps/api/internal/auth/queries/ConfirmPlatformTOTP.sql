-- name: ConfirmPlatformTOTP :execrows
UPDATE platform_totp SET confirmed_at = sqlc.arg(now)::timestamptz, last_step = sqlc.arg(step)::bigint
WHERE staff_id = sqlc.arg(staff_id)::bigint AND confirmed_at IS NULL;
