-- name: CustomerPlansPage :many
-- One page of a customer's plans as the shop reads them, newest first.
SELECT s.uuid::text AS uuid, s.metal::text AS metal, s.amount_paise, s.frequency::text AS frequency,
       to_char(s.run_time, 'HH24:MI') AS run_time, COALESCE(s.day_of_week, 0)::int4 AS day_of_week,
       COALESCE(s.day_of_month, 0)::int4 AS day_of_month, s.status::text AS status, s.failure_count, s.next_run_at,
       s.created_at
FROM sips s
WHERE s.tenant_id = sqlc.arg(tenant_id)::bigint AND s.customer_id = sqlc.arg(customer_id)::bigint
  AND (s.created_at, s.uuid) < (sqlc.arg(after_at)::timestamptz, sqlc.arg(after_uuid)::uuid)
ORDER BY s.created_at DESC, s.uuid DESC
LIMIT sqlc.arg(max_rows);
