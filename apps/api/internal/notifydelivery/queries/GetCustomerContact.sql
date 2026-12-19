-- name: GetCustomerContact :one
-- The customer's contact details and the shop name for the message text. Read inside a tenant transaction.
SELECT c.id, c.uuid, c.phone, c.whatsapp, c.email, t.name AS shop
FROM customers c
JOIN tenants t ON t.id = c.tenant_id
WHERE c.tenant_id = sqlc.arg(tenant_id) AND c.uuid = sqlc.arg(uuid);
