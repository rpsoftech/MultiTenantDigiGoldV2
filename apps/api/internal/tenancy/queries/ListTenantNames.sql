-- name: ListTenantNames :many
SELECT id, uuid::text AS uuid, name FROM tenants WHERE id = ANY(sqlc.arg(ids)::bigint[]);
