-- name: ListReports :many
-- The current report (highest version) of each business day, newest day first.
SELECT DISTINCT ON (business_date) * FROM recon_reports
WHERE tenant_id = sqlc.arg(tenant_id)
  AND business_date >= sqlc.arg(from_date) AND business_date <= sqlc.arg(to_date)
ORDER BY business_date DESC, version DESC
LIMIT sqlc.arg(max_rows);
