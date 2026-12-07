-- name: MoveRun :execrows
-- Moves a run from one state to the next. The old state is part of the match, so a run that another worker
-- already moved is not touched and the caller sees zero rows.
UPDATE sip_runs
SET outcome = sqlc.arg(to_outcome),
    attempts = attempts + sqlc.arg(attempt_step)::int4,
    failure_reason = COALESCE(sqlc.narg(failure_reason)::text, failure_reason),
    provider_payment_id = COALESCE(sqlc.narg(provider_payment_id)::text, provider_payment_id),
    transaction_id = COALESCE(sqlc.narg(transaction_id)::bigint, transaction_id),
    completed_at = sqlc.narg(completed_at),
    updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND outcome = sqlc.arg(from_outcome);
