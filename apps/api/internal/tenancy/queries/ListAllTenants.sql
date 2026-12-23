-- name: ListAllTenants :many
-- tenant_uuid empty lists every tenant, one page in order of creation. after_uuid empty starts at the first; one that
-- names no tenant gives an empty page.
SELECT t.id, t.uuid::text AS uuid, t.name, t.status::text AS status, t.billing_model, t.export_until,
       t.is_platform_default, t.created_at,
       COALESCE(array_agg(d.domain ORDER BY d.is_primary DESC, d.id) FILTER (WHERE d.id IS NOT NULL), '{}')::text[] AS domains
FROM tenants t LEFT JOIN tenant_domains d ON d.tenant_id = t.id
WHERE (sqlc.arg(tenant_uuid)::text = '' OR t.uuid::text = sqlc.arg(tenant_uuid)::text)
  AND (sqlc.arg(after_uuid)::text = '' OR t.id > (SELECT a.id FROM tenants a WHERE a.uuid::text = sqlc.arg(after_uuid)::text))
GROUP BY t.id ORDER BY t.id
LIMIT sqlc.arg(max_rows)::int;
