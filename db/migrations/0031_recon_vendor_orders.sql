-- Reconciliation compares dynamic price sales with vendor orders (issue #148). A report can now say the vendor side
-- was checked, and hold vendor findings. Such a finding has provider 'vendor_platform', the order's idempotency key
-- (sale:<transaction uuid>) as provider_payment_id and the sale's uuid as transaction_uuid.

ALTER TABLE recon_reports DROP CONSTRAINT recon_reports_vendor_check_check;
ALTER TABLE recon_reports ADD CONSTRAINT recon_reports_vendor_check_check
    CHECK (vendor_check IN ('checked', 'not_available'));

ALTER TABLE recon_findings DROP CONSTRAINT recon_findings_finding_type_check;
ALTER TABLE recon_findings ADD CONSTRAINT recon_findings_finding_type_check CHECK (finding_type IN (
    'missing_credit', 'credit_without_captured_payment', 'amount_mismatch', 'metal_mismatch', 'duplicate_credit',
    'refunded_but_credited', 'captured_unrecorded',
    'vendor_order_missing', 'vendor_order_failed', 'vendor_order_pending', 'vendor_order_mismatch'));

-- One shop's orders of one day.
CREATE INDEX vendor_orders_tenant_day ON vendor_orders (tenant_id, created_at);
