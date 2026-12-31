-- name: CountMFAAttempt :exec
UPDATE staff_mfa_challenges SET attempts = sqlc.arg(attempts)::smallint, consumed_at = sqlc.narg(consumed_at)
WHERE id = sqlc.arg(id)::bigint;
