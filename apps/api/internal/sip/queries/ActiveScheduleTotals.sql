-- name: ActiveScheduleTotals :many
-- Active plans whose next debit is before the given time, grouped by schedule.
SELECT frequency::text AS frequency, to_char(run_time, 'HH24:MI') AS run_time, COALESCE(day_of_week, 0)::int4 AS day_of_week,
       COALESCE(day_of_month, 0)::int4 AS day_of_month, count(*)::bigint AS plans,
       COALESCE(sum(amount_paise), 0)::bigint AS amount_paise
FROM sips
WHERE status = 'active' AND next_run_at < sqlc.arg(until)::timestamptz
GROUP BY frequency, run_time, day_of_week, day_of_month;
