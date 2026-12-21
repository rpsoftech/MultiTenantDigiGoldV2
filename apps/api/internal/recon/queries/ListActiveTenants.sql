-- name: ListActiveTenants :many
-- The tenants to reconcile (needs SetReconScan). Only the id and uuid are read.
SELECT id, uuid::text AS uuid FROM tenants WHERE status = 'active' ORDER BY id;
