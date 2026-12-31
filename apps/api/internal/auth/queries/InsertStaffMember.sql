-- name: InsertStaffMember :one
-- No row when the email is taken.
INSERT INTO staff_users (tenant_id, email, role, password_hash)
VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(email), sqlc.arg(role)::text::staff_role_t, sqlc.arg(password_hash))
ON CONFLICT (tenant_id, email) DO NOTHING
RETURNING id, uuid::text AS uuid, created_at;
