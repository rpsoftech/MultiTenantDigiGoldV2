-- name: GetReport :one
SELECT r.*, NOT EXISTS (
    SELECT 1 FROM recon_reports n
    WHERE n.tenant_id = r.tenant_id AND n.business_date = r.business_date AND n.version > r.version
) AS is_current
FROM recon_reports r
WHERE r.tenant_id = sqlc.arg(tenant_id) AND r.uuid = sqlc.arg(uuid)::uuid;
