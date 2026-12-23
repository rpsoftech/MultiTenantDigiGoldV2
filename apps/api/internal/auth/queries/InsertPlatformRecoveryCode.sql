-- name: InsertPlatformRecoveryCode :exec
INSERT INTO platform_recovery_codes (staff_id, code_hash, created_at)
VALUES (sqlc.arg(staff_id)::bigint, sqlc.arg(code_hash), sqlc.arg(now)::timestamptz);
