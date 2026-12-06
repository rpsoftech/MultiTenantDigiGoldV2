-- name: UpsertCustomerByPhone :one
INSERT INTO customers (tenant_id, phone) VALUES ($1, $2)
ON CONFLICT (tenant_id, phone) DO UPDATE SET phone = EXCLUDED.phone
RETURNING id, uuid::text, (xmax = 0);
