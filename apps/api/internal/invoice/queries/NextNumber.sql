-- name: NextNumber :one
-- Takes the next serial of a series and year. The row stays locked until the transaction ends, and the document is
-- inserted in that same transaction, so a rolled back issue gives the serial back: the series has no gaps.
INSERT INTO invoice_counters (tenant_id, series, fiscal_year, last_seq)
VALUES (sqlc.arg(tenant_id), sqlc.arg(series), sqlc.arg(fiscal_year), 1)
ON CONFLICT (tenant_id, series, fiscal_year) DO UPDATE SET last_seq = invoice_counters.last_seq + 1
RETURNING last_seq;
