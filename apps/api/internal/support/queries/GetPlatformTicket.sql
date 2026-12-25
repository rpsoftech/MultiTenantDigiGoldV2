-- name: GetPlatformTicket :one
-- One ticket raised to the platform, of any tenant. Only a platform support transaction can see these rows, and
-- raised_to 'platform' is also part of the policy: a customer to tenant ticket never matches.
SELECT * FROM support_tickets WHERE uuid = sqlc.arg(uuid)::uuid AND raised_to = 'platform';
