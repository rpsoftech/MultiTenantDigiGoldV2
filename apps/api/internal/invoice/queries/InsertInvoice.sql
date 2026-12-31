-- name: InsertInvoice :one
INSERT INTO invoices (tenant_id, customer_id, transaction_id, transaction_uuid, kind, fiscal_year, seq, number, original_invoice_id,
    issued_at, supply_at, seller_legal_name, seller_gstin, seller_state_code, seller_address, buyer_name, buyer_address, metal,
    hsn_code, quantity_mg, rate_paise_g, gross_paise, discount_paise, total_paise, gst_bps, taxable_paise, cgst_paise, sgst_paise,
    igst_paise)
VALUES (sqlc.arg(tenant_id), sqlc.arg(customer_id), sqlc.arg(transaction_id), sqlc.arg(transaction_uuid), sqlc.arg(kind),
    sqlc.arg(fiscal_year), sqlc.arg(seq), sqlc.arg(number), sqlc.narg(original_invoice_id), sqlc.arg(issued_at), sqlc.arg(supply_at),
    sqlc.arg(seller_legal_name), sqlc.arg(seller_gstin), sqlc.arg(seller_state_code), sqlc.arg(seller_address), sqlc.arg(buyer_name),
    sqlc.arg(buyer_address), sqlc.arg(metal)::text::metal_t, sqlc.arg(hsn_code), sqlc.arg(quantity_mg), sqlc.arg(rate_paise_g),
    sqlc.arg(gross_paise), sqlc.arg(discount_paise), sqlc.arg(total_paise), sqlc.arg(gst_bps), sqlc.arg(taxable_paise),
    sqlc.arg(cgst_paise), sqlc.arg(sgst_paise), sqlc.arg(igst_paise))
RETURNING *;
