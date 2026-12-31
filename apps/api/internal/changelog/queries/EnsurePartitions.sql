-- name: EnsurePartitions :one
-- Creates the monthly change log partitions from this month to months_ahead months later; returns how many it made.
SELECT changelog.ensure_partitions(sqlc.arg(months_ahead)::int)::int AS created;
