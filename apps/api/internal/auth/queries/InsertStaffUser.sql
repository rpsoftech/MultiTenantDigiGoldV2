-- name: InsertStaffUser :one
INSERT INTO staff_users (tenant_id, email, role, password_hash)
VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(email), sqlc.arg(role)::text::staff_role_t, sqlc.arg(password_hash))
RETURNING uuid::text AS uuid;
