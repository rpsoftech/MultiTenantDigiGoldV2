-- name: InsertFlag :one
-- Raises a flag. The same facts raise it once: a second insert with the same dedup key returns no row.
INSERT INTO fraud_flags (tenant_id, customer_id, rule, severity, reason_code, rule_version, settings_version, dedup_key,
                         detail, subject_uuid, hold, created_at)
VALUES (sqlc.arg(tenant_id), sqlc.narg(customer_id), sqlc.arg(rule), sqlc.arg(severity), sqlc.arg(reason_code),
        sqlc.arg(rule_version), sqlc.arg(settings_version), sqlc.arg(dedup_key), sqlc.arg(detail)::jsonb,
        sqlc.narg(subject_uuid)::uuid, sqlc.arg(hold), sqlc.arg(now))
ON CONFLICT (tenant_id, dedup_key) DO NOTHING
RETURNING id, uuid::text AS uuid, created_at;
