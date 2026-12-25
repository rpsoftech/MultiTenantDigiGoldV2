-- name: IsHeld :one
-- True while a flag holds or blocks the withdrawal request.
SELECT EXISTS (
    SELECT 1 FROM fraud_flags WHERE tenant_id = sqlc.arg(tenant_id) AND subject_uuid = sqlc.arg(subject_uuid)::uuid
      AND hold IN ('held', 'blocked'))::boolean AS held;
