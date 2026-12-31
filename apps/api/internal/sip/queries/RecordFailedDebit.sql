-- name: RecordFailedDebit :one
-- One more failed debit in a row. At max_failures the SIP is cancelled in the same statement.
UPDATE sips
SET failure_count = failure_count + 1,
    status = CASE WHEN failure_count + 1 >= sqlc.arg(max_failures)::int4 THEN 'cancelled'::sip_status_t ELSE status END,
    cancelled_at = CASE WHEN failure_count + 1 >= sqlc.arg(max_failures)::int4 THEN sqlc.arg(now)::timestamptz ELSE cancelled_at END,
    cancel_reason = CASE WHEN failure_count + 1 >= sqlc.arg(max_failures)::int4 THEN 'failed_debits' ELSE cancel_reason END,
    updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id)
RETURNING failure_count, status::text AS status;
