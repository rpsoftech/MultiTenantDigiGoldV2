-- name: InsertConsent :one
-- Records the acceptance of a terms version with the IP it came from. A second acceptance of the same version
-- conflicts and returns no row: the first acceptance, with its IP and time, stays the evidence.
INSERT INTO customer_consents (tenant_id, customer_id, terms_version_id, accepted_at, ip)
VALUES (sqlc.arg(tenant_id), sqlc.arg(customer_id), sqlc.arg(terms_version_id), sqlc.arg(now), sqlc.arg(ip)::text::inet)
ON CONFLICT (customer_id, terms_version_id) DO NOTHING
RETURNING id;
