-- name: MoveRun :execrows
-- Moves a run from one state to the next. The old state is part of the match, so a run that another worker
-- already moved is not touched and the caller sees zero rows. reset_attempts starts the counter over at attempt_step:
-- the wait for the market before the debit and the retries of the credit after it are counted apart.
UPDATE sip_runs
SET outcome = sqlc.arg(to_outcome),
    attempts = CASE WHEN sqlc.arg(reset_attempts)::bool THEN sqlc.arg(attempt_step)::int4 ELSE attempts + sqlc.arg(attempt_step)::int4 END,
    failure_reason = COALESCE(sqlc.narg(failure_reason)::text, failure_reason),
    provider_payment_id = COALESCE(sqlc.narg(provider_payment_id)::text, provider_payment_id),
    transaction_id = COALESCE(sqlc.narg(transaction_id)::bigint, transaction_id),
    completed_at = sqlc.narg(completed_at),
    updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND outcome = sqlc.arg(from_outcome);
