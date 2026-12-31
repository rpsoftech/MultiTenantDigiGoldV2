-- name: TenantUnshipped :many
SELECT id, tenant_id, table_name, row_key, op, row_version, data, actor_kind, COALESCE(actor_ref, ''),
       COALESCE(request_id, ''), txid::text::bigint, schema_version, created_at
FROM changelog.entries
WHERE tenant_id = $1 AND txid > (SELECT w.txid FROM changelog.watermark w)
ORDER BY txid, id;
