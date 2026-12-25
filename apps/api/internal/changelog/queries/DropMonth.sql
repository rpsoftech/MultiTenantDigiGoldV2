-- name: DropMonth :one
-- Drops one month's partition, or fails when anything of it is not proven to be in the archive.
SELECT changelog.drop_month(sqlc.arg(month)::date, sqlc.arg(keep_months)::int, sqlc.arg(verified)::bigint[])::bigint AS dropped;
