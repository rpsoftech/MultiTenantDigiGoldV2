-- name: UseStaffRecoveryCode :execrows
UPDATE staff_recovery_codes SET used_at = sqlc.arg(now)::timestamptz
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND staff_id = sqlc.arg(staff_id)::bigint
  AND code_hash = sqlc.arg(code_hash) AND used_at IS NULL;
