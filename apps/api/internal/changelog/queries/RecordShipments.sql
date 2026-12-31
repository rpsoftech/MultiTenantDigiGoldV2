-- name: RecordShipments :one
-- Records the verified files of one run and moves the watermark, or fails when another shipper moved it first.
SELECT changelog.record_shipments(sqlc.arg(prev_txid)::bigint, sqlc.arg(next_txid)::bigint, sqlc.arg(files)::jsonb)::int AS recorded;
