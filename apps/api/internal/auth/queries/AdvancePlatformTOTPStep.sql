-- name: AdvancePlatformTOTPStep :execrows
UPDATE platform_totp SET last_step = sqlc.arg(step)::bigint
WHERE staff_id = sqlc.arg(staff_id)::bigint AND confirmed_at IS NOT NULL AND last_step < sqlc.arg(step)::bigint;
