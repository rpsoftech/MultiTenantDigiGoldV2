-- name: RunTotalsBetween :many
SELECT outcome, count(*)::bigint AS runs, COALESCE(sum(amount_paise), 0)::bigint AS amount_paise
FROM sip_runs
WHERE scheduled_for >= sqlc.arg(since)::timestamptz AND scheduled_for < sqlc.arg(until)::timestamptz
GROUP BY outcome ORDER BY outcome;
