-- name: GetPlatformPasswordForUpdate :one
-- Not FOR UPDATE: a sign in that is finishing refers to the row, and the two would deadlock.
SELECT password_hash FROM staff_users WHERE tenant_id IS NULL AND id = sqlc.arg(id)::bigint AND active FOR NO KEY UPDATE;
