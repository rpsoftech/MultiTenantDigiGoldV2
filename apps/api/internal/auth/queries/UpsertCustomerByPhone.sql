-- name: UpsertCustomerByPhone :one
-- The no-op update makes RETURNING work on conflict. xmax is 0 only for a freshly inserted row.
INSERT INTO customers (tenant_id, phone) VALUES (sqlc.arg(tenant_id), sqlc.arg(phone))
ON CONFLICT (tenant_id, phone) DO UPDATE SET phone = EXCLUDED.phone
RETURNING id, uuid::text AS uuid, (xmax = 0)::bool AS created;
