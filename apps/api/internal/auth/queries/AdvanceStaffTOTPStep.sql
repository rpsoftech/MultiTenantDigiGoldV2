-- name: AdvanceStaffTOTPStep :execrows
-- Accept a time step only once: it must be newer than the last accepted one.
UPDATE staff_totp SET last_step = sqlc.arg(step)::bigint
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND staff_id = sqlc.arg(staff_id)::bigint
  AND confirmed_at IS NOT NULL AND last_step < sqlc.arg(step)::bigint;
