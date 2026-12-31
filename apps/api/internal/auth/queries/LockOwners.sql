-- name: LockOwners :many
-- The tenant's owners, locked until the transaction ends, so two owners cannot demote each other at the same time.
SELECT id, active FROM staff_users
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND role = 'owner' ORDER BY id FOR UPDATE;
