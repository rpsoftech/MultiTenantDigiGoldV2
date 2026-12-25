-- name: InsertWalkInCustomer :one
-- No row means the phone number has an account already, which is left as it is.
INSERT INTO customers (tenant_id, phone, first_name, last_name)
VALUES (sqlc.arg(tenant_id), sqlc.arg(phone), sqlc.arg(first_name)::text, NULLIF(sqlc.arg(last_name)::text, ''))
ON CONFLICT (tenant_id, phone) DO NOTHING
RETURNING id, uuid::text AS uuid;
