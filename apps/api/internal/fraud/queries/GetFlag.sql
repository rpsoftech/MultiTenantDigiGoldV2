-- name: GetFlag :one
SELECT f.id, f.uuid::text AS uuid, f.rule, f.severity, f.reason_code, f.rule_version, f.settings_version, f.status, f.hold,
       f.detail, COALESCE(f.subject_uuid::text, '')::text AS subject_uuid, COALESCE(c.uuid::text, '')::text AS customer_uuid, f.created_at, f.resolved_at, f.resolution_note
FROM fraud_flags f
LEFT JOIN customers c ON c.id = f.customer_id
WHERE f.tenant_id = sqlc.arg(tenant_id) AND f.uuid = sqlc.arg(uuid)::uuid;
