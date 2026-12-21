-- name: ShipWatermark :one
-- The highest transaction id already shipped to the archive.
SELECT changelog.ship_watermark()::bigint AS txid;
