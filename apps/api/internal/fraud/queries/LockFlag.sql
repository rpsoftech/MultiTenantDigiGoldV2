-- name: LockFlag :one
SELECT id, rule, reason_code, rule_version, settings_version, status, hold, detail, COALESCE(subject_uuid::text, '')::text AS subject_uuid
FROM fraud_flags WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)::uuid FOR UPDATE;
