-- name: CountStaffByEmail :one
-- With app.lookup_staff_email set, row-level security shows every account of that one address.
SELECT count(*) FILTER (WHERE tenant_id IS NULL) AS platform, count(*) FILTER (WHERE tenant_id IS NOT NULL) AS tenant
FROM staff_users WHERE lower(email) = sqlc.arg(email);
