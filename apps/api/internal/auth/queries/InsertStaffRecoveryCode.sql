-- name: InsertStaffRecoveryCode :exec
INSERT INTO staff_recovery_codes (tenant_id, staff_id, code_hash, created_at)
VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(staff_id)::bigint, sqlc.arg(code_hash), sqlc.arg(now)::timestamptz);
