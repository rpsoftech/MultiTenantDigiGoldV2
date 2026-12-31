-- name: ConsumeMFAChallenge :exec
UPDATE staff_mfa_challenges SET consumed_at = sqlc.arg(now)::timestamptz WHERE id = sqlc.arg(id)::bigint;
