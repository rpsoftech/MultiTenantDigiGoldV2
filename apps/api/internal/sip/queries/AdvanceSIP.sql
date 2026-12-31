-- name: AdvanceSIP :exec
UPDATE sips SET next_run_at = sqlc.arg(next_run_at), updated_at = sqlc.arg(now) WHERE id = sqlc.arg(id);
