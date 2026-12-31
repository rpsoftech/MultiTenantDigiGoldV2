-- name: CountOTPAttempt :exec
UPDATE otp_challenges SET attempts = sqlc.arg(attempts), consumed_at = sqlc.narg(consumed_at) WHERE id = sqlc.arg(id);
