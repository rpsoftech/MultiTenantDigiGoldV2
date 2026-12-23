-- name: Unshipped :many
SELECT table_name, row_key, row_version
FROM changelog.entries
WHERE txid > (SELECT w.txid FROM changelog.watermark w);
