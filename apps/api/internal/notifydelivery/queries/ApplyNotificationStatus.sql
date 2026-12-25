-- name: ApplyNotificationStatus :execrows
-- Status only moves forward (see notification_status_rank), so a late or repeated report changes nothing.
UPDATE notifications
SET status = sqlc.arg(status)::text,
    sent_at = CASE WHEN sqlc.arg(status)::text IN ('sent', 'delivered', 'read') THEN COALESCE(sent_at, sqlc.arg(at)::timestamptz) ELSE sent_at END,
    delivered_at = CASE WHEN sqlc.arg(status)::text IN ('delivered', 'read') THEN COALESCE(delivered_at, sqlc.arg(at)::timestamptz) ELSE delivered_at END,
    read_at = CASE WHEN sqlc.arg(status)::text = 'read' THEN COALESCE(read_at, sqlc.arg(at)::timestamptz) ELSE read_at END,
    failed_at = CASE WHEN sqlc.arg(status)::text = 'failed' THEN COALESCE(failed_at, sqlc.arg(at)::timestamptz) ELSE failed_at END,
    last_error = CASE WHEN sqlc.arg(status)::text = 'failed' THEN sqlc.narg(error)::text ELSE last_error END,
    updated_at = sqlc.arg(at)::timestamptz
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)
  AND notification_status_rank(status) < notification_status_rank(sqlc.arg(status)::text);
