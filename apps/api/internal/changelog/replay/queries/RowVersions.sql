-- name: RowVersions :many
SELECT table_name, row_key, version
FROM changelog.row_versions
ORDER BY table_name, row_key;
