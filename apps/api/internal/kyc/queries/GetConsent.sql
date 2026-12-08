-- name: GetConsent :one
SELECT id FROM customer_consents WHERE customer_id = sqlc.arg(customer_id) AND terms_version_id = sqlc.arg(terms_version_id);
