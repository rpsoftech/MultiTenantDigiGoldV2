-- name: DefaultPartitionRows :one
-- True when entries fell into the default partition because their month had no partition. Should always be false.
SELECT changelog.default_partition_has_rows()::boolean AS has_rows;
