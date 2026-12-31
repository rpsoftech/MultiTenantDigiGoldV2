-- name: DeleteStaffRecoveryCodes :exec
DELETE FROM staff_recovery_codes WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND staff_id = sqlc.arg(staff_id)::bigint;
