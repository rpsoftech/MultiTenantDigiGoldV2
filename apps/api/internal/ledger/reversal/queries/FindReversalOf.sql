-- name: FindReversalOf :one
SELECT 1::int AS found FROM ledger_entries WHERE reverses_entry_id = $1;
