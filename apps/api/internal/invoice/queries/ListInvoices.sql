-- name: ListInvoices :many
-- Newest first, by (issued_at, uuid) so a page boundary never skips or repeats a document that shares a time. customer_id 0
-- means every customer of the tenant (staff). Without before_at the list starts at the newest. A credit note comes with the
-- number of the invoice it cancels.
SELECT sqlc.embed(i), o.number AS original_number
FROM invoices i
LEFT JOIN invoices o ON o.id = i.original_invoice_id
WHERE i.tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.arg(customer_id)::bigint = 0 OR i.customer_id = sqlc.arg(customer_id)::bigint)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (i.issued_at, i.uuid) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_uuid)::uuid))
ORDER BY i.issued_at DESC, i.uuid DESC
LIMIT sqlc.arg(max_rows);
