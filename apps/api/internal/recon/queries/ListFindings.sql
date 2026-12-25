-- name: ListFindings :many
SELECT * FROM recon_findings
WHERE tenant_id = sqlc.arg(tenant_id) AND report_id = sqlc.arg(report_id)
ORDER BY id;
