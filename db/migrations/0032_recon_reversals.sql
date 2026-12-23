-- Reconciliation sees ledger reversals (issue #21): a dynamic price sale that was reversed but is still bought, or
-- queued to be bought, from the vendor is its own finding.

ALTER TABLE recon_findings DROP CONSTRAINT recon_findings_finding_type_check;
ALTER TABLE recon_findings ADD CONSTRAINT recon_findings_finding_type_check CHECK (finding_type IN (
    'missing_credit', 'credit_without_captured_payment', 'amount_mismatch', 'metal_mismatch', 'duplicate_credit',
    'refunded_but_credited', 'captured_unrecorded',
    'vendor_order_missing', 'vendor_order_failed', 'vendor_order_pending', 'vendor_order_mismatch', 'vendor_order_reversed_sale'));

-- One shop's reversals of one day, and the reversals of one transaction.
CREATE INDEX ledger_entries_reversals_day ON ledger_entries (tenant_id, created_at) WHERE reverses_entry_id IS NOT NULL;
CREATE INDEX ledger_entries_reversals_txn ON ledger_entries (tenant_id, transaction_id) WHERE reverses_entry_id IS NOT NULL;
