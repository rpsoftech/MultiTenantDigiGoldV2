-- name: LatestReportForDay :one
SELECT * FROM recon_reports
WHERE tenant_id = sqlc.arg(tenant_id) AND business_date = sqlc.arg(business_date)
ORDER BY version DESC
LIMIT 1;
