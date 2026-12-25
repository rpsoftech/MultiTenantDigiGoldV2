-- name: SetSIPStatus :exec
-- Pause, resume or cancel by the customer. next_run_at is set on resume only.
UPDATE sips
SET status = sqlc.arg(status)::sip_status_t,
    next_run_at = COALESCE(sqlc.narg(next_run_at)::timestamptz, next_run_at),
    cancelled_at = CASE WHEN sqlc.arg(status)::sip_status_t = 'cancelled' THEN sqlc.arg(now)::timestamptz ELSE cancelled_at END,
    cancel_reason = CASE WHEN sqlc.arg(status)::sip_status_t = 'cancelled' THEN sqlc.narg(cancel_reason)::text ELSE cancel_reason END,
    updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id);
