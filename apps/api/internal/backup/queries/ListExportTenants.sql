-- name: ListExportTenants :many
-- The tenants to export (needs SetExportScan): active ones, and lapsed ones, which are read only but keep their exports.
SELECT id, uuid::text AS uuid, status::text AS status, export_until
FROM tenants WHERE status IN ('active', 'lapsed') ORDER BY id;
