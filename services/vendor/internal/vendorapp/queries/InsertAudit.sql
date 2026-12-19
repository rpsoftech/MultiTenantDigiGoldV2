-- name: InsertAudit :exec
INSERT INTO vendor_audit (actor, action, tenant_id, detail) VALUES ($1, $2, $3, $4);
