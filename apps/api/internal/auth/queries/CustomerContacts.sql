-- name: CustomerContacts :many
SELECT id, uuid::text AS uuid, trim(concat_ws(' ', first_name, last_name))::text AS name, phone FROM customers
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = ANY(sqlc.arg(ids)::bigint[]);
