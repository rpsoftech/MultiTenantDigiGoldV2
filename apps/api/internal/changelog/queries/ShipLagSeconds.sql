-- name: ShipLagSeconds :one
-- Seconds the oldest unshipped entry has waited; -1 when everything is shipped.
SELECT COALESCE(changelog.ship_lag_seconds(), -1)::float8 AS seconds;
