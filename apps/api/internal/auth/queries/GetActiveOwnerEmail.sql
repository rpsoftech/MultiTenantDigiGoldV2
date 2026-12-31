-- name: GetActiveOwnerEmail :one
SELECT email FROM staff_users
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND uuid = sqlc.arg(uuid)::uuid AND role = 'owner' AND active;
