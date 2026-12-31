-- name: LockSIP :one
-- Locks the SIP for a change of its status.
SELECT s.id, s.status::text AS status, s.frequency::text AS frequency, to_char(s.run_time, 'HH24:MI') AS run_time,
       COALESCE(s.day_of_week, 0)::int4 AS day_of_week, COALESCE(s.day_of_month, 0)::int4 AS day_of_month, s.next_run_at
FROM sips s
WHERE s.uuid = sqlc.arg(uuid)::uuid
FOR UPDATE;
