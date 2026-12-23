-- name: AdminListSIPs :many
-- Every plan of the shop, newest first, with the outcome of its latest run that is not still to come.
SELECT s.uuid::text AS uuid, c.uuid::text AS customer_uuid,
       trim(concat_ws(' ', c.first_name, c.last_name))::text AS customer_name, c.phone AS customer_phone,
       s.metal::text AS metal, s.amount_paise, s.frequency::text AS frequency, to_char(s.run_time, 'HH24:MI') AS run_time,
       COALESCE(s.day_of_week, 0)::int4 AS day_of_week, COALESCE(s.day_of_month, 0)::int4 AS day_of_month,
       s.status::text AS status, s.failure_count, s.next_run_at, s.created_at,
       COALESCE((SELECT r.outcome FROM sip_runs r WHERE r.sip_id = s.id AND r.outcome <> 'scheduled'
                 ORDER BY r.scheduled_for DESC LIMIT 1), '')::text AS last_outcome
FROM sips s
JOIN customers c ON c.id = s.customer_id
WHERE (sqlc.arg(status)::text = '' OR s.status::text = sqlc.arg(status)::text)
  AND (NOT sqlc.arg(failing)::boolean OR s.failure_count > 0)
  AND (sqlc.arg(before_uuid)::text = '' OR (s.created_at, s.id) <
       (SELECT b.created_at, b.id FROM sips b WHERE b.uuid = NULLIF(sqlc.arg(before_uuid)::text, '')::uuid))
ORDER BY s.created_at DESC, s.id DESC
LIMIT sqlc.arg(max_rows);
