-- name: ResolveFlag :exec
UPDATE fraud_flags
SET status = sqlc.arg(status), hold = sqlc.arg(hold), resolved_by = sqlc.arg(staff_id), resolved_at = sqlc.arg(now),
    resolution_note = sqlc.arg(note)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND status = 'open';
