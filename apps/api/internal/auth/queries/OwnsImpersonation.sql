-- name: OwnsImpersonation :one
-- Whether the platform user opened that impersonation, ended or not.
SELECT EXISTS (SELECT 1 FROM impersonation_sessions
    WHERE uuid::text = sqlc.arg(session_uuid)::text AND staff_id = sqlc.arg(staff_id)::bigint);
