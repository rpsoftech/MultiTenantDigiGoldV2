-- name: DelayRun :exec
-- Puts a run that is still open behind the others. A failed try adds to error_count and, after free_tries of them in a
-- row, makes the run wait: first_wait, doubled with every further error, never more than max_wait. Any other try
-- starts the count again and adds no wait.
UPDATE sip_runs
SET error_count = CASE WHEN sqlc.arg(failed)::bool THEN error_count + 1 ELSE 0 END,
    next_attempt_at = sqlc.arg(now)::timestamptz + CASE
        WHEN sqlc.arg(failed)::bool AND error_count >= sqlc.arg(free_tries)::int4
        THEN LEAST(make_interval(secs => sqlc.arg(first_wait_secs)::float8 * power(2, LEAST(error_count - sqlc.arg(free_tries)::int4, 20))),
                   make_interval(secs => sqlc.arg(max_wait_secs)::float8))
        ELSE interval '0' END
WHERE uuid = sqlc.arg(uuid)::uuid AND outcome IN ('scheduled', 'charging', 'refunding');
