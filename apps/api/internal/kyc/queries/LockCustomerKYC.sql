-- name: LockCustomerKYC :one
-- The customer's tier and name, with the row locked: attempts of one customer queue behind each other, and the name
-- cannot change between being compared with the PAN holder's and the tier being raised.
SELECT kyc_tier::text AS kyc_tier, trim(concat_ws(' ', first_name, last_name))::text AS name
FROM customers WHERE id = sqlc.arg(id)
FOR NO KEY UPDATE;
