-- name: DeleteStaffTOTP :execrows
DELETE FROM staff_totp WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND staff_id = sqlc.arg(staff_id)::bigint;
