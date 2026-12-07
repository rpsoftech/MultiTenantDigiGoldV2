-- name: FindReversalOf :one
SELECT uuid::text FROM ledger_entries WHERE reverses_entry_id = $1;
