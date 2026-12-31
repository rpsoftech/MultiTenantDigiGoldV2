-- name: ListReconTenants :many
-- The tenants to reconcile (needs SetReconScan): every one, because money paid to a lapsed or suspended shop must
-- still be checked. Only the id and uuid are read.
SELECT id, uuid::text AS uuid FROM tenants ORDER BY id;
