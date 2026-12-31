-- name: Columns :many
SELECT attname::text, attgenerated <> '', pg_get_serial_sequence($1::text, attname::text)
FROM pg_attribute
WHERE attrelid = $1::text::regclass AND attnum > 0 AND NOT attisdropped
ORDER BY attnum;
