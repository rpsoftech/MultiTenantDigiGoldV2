-- name: ListActiveOwnerUUIDs :many
SELECT uuid::text AS uuid FROM staff_users
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND role = 'owner' AND active ORDER BY id;
