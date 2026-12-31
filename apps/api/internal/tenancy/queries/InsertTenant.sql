-- name: InsertTenant :one
INSERT INTO tenants (id, name) VALUES (sqlc.arg(id)::bigint, sqlc.arg(name)) RETURNING uuid::text AS uuid;
