-- name: TrackedTables :many
SELECT table_name, key_column, dropped_columns, schema_version
FROM changelog.tracked_tables
ORDER BY table_name;
