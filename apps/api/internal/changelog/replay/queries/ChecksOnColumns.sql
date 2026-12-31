-- name: ChecksOnColumns :many
-- Check constraints that name one of the columns.
SELECT c.conname::text
FROM pg_constraint c
WHERE c.conrelid = $1::text::regclass AND c.contype = 'c'
  AND c.conkey && ARRAY(SELECT a.attnum FROM pg_attribute a WHERE a.attrelid = c.conrelid AND a.attname = ANY ($2::text[]));
