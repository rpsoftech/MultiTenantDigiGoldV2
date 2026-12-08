-- name: LockDueSIP :one
-- Takes one SIP whose next debit is inside the window. SKIP LOCKED: another scheduler holding it means it is being planned.
SELECT s.id, s.customer_id, s.amount_paise, s.frequency::text AS frequency, to_char(s.run_time, 'HH24:MI') AS run_time,
       COALESCE(s.day_of_week, 0)::int4 AS day_of_week, COALESCE(s.day_of_month, 0)::int4 AS day_of_month, s.next_run_at AS next_run_at,
       s.payment_provider
FROM sips s
WHERE s.uuid = sqlc.arg(uuid)::uuid AND s.status = 'active' AND s.next_run_at < sqlc.arg(horizon)
FOR UPDATE OF s SKIP LOCKED;
