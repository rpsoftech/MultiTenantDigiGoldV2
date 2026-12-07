-- name: ResetFailedDebits :exec
UPDATE sips SET failure_count = 0, updated_at = sqlc.arg(now) WHERE id = sqlc.arg(id) AND failure_count <> 0;
