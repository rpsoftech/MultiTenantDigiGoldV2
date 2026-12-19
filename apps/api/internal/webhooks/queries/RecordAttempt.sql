-- name: RecordAttempt :exec
INSERT INTO webhook_delivery_attempts (tenant_id, delivery_id, attempt_no, started_at, duration_ms, status_code, error)
VALUES (sqlc.arg(tenant_id), sqlc.arg(delivery_id), sqlc.arg(attempt_no), sqlc.arg(started_at), sqlc.arg(duration_ms),
        sqlc.narg(status_code), sqlc.narg(error));
