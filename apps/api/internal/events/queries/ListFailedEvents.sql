-- name: ListFailedEvents :many
-- Locked events, newest first, of every tenant (needs SetEventsScan). tenant_id 0 means all tenants.
SELECT uuid, tenant_id, event_type, schema_version, attempts, failure_reason, last_error, first_failed_at, failed_at, requeued_count
FROM events
WHERE failed_at IS NOT NULL
  AND (sqlc.arg(tenant_id)::bigint = 0 OR tenant_id = sqlc.arg(tenant_id)::bigint)
  AND (sqlc.arg(event_type)::text = '' OR event_type = sqlc.arg(event_type)::text)
ORDER BY failed_at DESC
LIMIT sqlc.arg(max_rows);
