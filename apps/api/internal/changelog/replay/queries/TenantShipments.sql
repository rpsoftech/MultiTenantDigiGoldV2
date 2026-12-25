-- name: TenantShipments :many
SELECT tenant_id, object_key, row_count, size_bytes, sha256, txid_from::text::bigint, txid_to::text::bigint
FROM changelog.shipments
WHERE tenant_id = $1
ORDER BY txid_from, id;
