-- name: Shipments :many
SELECT tenant_id, object_key, row_count, size_bytes, sha256, txid_from::text::bigint, txid_to::text::bigint
FROM changelog.shipments
ORDER BY id;
