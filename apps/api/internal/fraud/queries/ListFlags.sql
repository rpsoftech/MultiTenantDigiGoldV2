-- name: ListFlags :many
-- Flags of the tenant, newest first. Empty filters match everything. The cursor is the id of the last flag of the
-- previous page (0 for the first page).
SELECT f.id, f.uuid::text AS uuid, f.rule, f.severity, f.reason_code, f.rule_version, f.settings_version, f.status, f.hold,
       f.detail, COALESCE(f.subject_uuid::text, '')::text AS subject_uuid, COALESCE(c.uuid::text, '')::text AS customer_uuid, f.created_at, f.resolved_at, f.resolution_note
FROM fraud_flags f
LEFT JOIN customers c ON c.id = f.customer_id
WHERE f.tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.arg(status)::text = '' OR f.status = sqlc.arg(status)::text)
  AND (sqlc.arg(rule)::text = '' OR f.rule = sqlc.arg(rule)::text)
  AND (sqlc.arg(customer_uuid)::text = '' OR c.uuid = NULLIF(sqlc.arg(customer_uuid)::text, '')::uuid)
  AND (sqlc.arg(after_id)::bigint = 0 OR f.id < sqlc.arg(after_id)::bigint)
ORDER BY f.id DESC
LIMIT sqlc.arg(max_rows);
