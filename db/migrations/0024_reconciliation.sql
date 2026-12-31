-- 0024_reconciliation.sql
-- Daily reconciliation reports (issue #21). A worker job compares, for one business day in India time (IST), the
-- tenant's payment gateway against our purchase rows and our ledger, and stores what it found.
--
--   * recon_reports holds one row per run result. Reports are versioned and append-only: a re-run for a day writes a
--     new version only when its outcome differs from the latest version of that day (same fingerprint: nothing is
--     written). The highest version of a day is the current report; older versions are kept as history.
--   * recon_findings holds one row per mismatch. It carries our own public ids, the gateway's payment id (an
--     identifier, not a secret), amounts in paise and metal in milligrams. It never holds a gateway payload, a
--     credential or customer data.
--   * Neither table can be updated, deleted or truncated (trigger and privileges), like the ledger. A correction is a
--     later report, never an edit. Findings never change the ledger.
--   * status: completed (compared), skipped (the tenant has no payment gateway, gateway_check = no_gateway) or
--     failed (the run could not finish, failure_code says why in a short machine code).
--   * vendor_check is not_available until the vendor auto-purchase hand-off exists (issue #15): there are no vendor
--     orders to compare against, and the report says so instead of reporting a clean result.
--   * The worker must find every active tenant. recon_scan lets a transaction read the tenants table when
--     app.recon_scan is 'on', the same narrow door the SIP scheduler uses; the job reads only the id, uuid and status.

CREATE TABLE recon_reports (
    id                   bigserial PRIMARY KEY,
    uuid                 uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id            bigint NOT NULL REFERENCES tenants(id),
    -- The business day in IST. window_start and window_end are its bounds in UTC.
    business_date        date NOT NULL,
    version              integer NOT NULL CHECK (version >= 1),
    status               text NOT NULL CHECK (status IN ('completed', 'skipped', 'failed')),
    gateway_check        text NOT NULL CHECK (gateway_check IN ('checked', 'no_gateway', 'failed')),
    vendor_check         text NOT NULL CHECK (vendor_check IN ('not_available')),
    provider             text CHECK (provider ~ '^[a-z][a-z0-9_]*$'),
    window_start         timestamptz NOT NULL,
    window_end           timestamptz NOT NULL,
    gateway_payments     integer NOT NULL DEFAULT 0 CHECK (gateway_payments >= 0),
    recorded_payments    integer NOT NULL DEFAULT 0 CHECK (recorded_payments >= 0),
    ledger_credits       integer NOT NULL DEFAULT 0 CHECK (ledger_credits >= 0),
    gateway_captured_paise bigint NOT NULL DEFAULT 0,
    ledger_credited_paise  bigint NOT NULL DEFAULT 0,
    ledger_credited_gold_mg   bigint NOT NULL DEFAULT 0,
    ledger_credited_silver_mg bigint NOT NULL DEFAULT 0,
    finding_count        integer NOT NULL DEFAULT 0 CHECK (finding_count >= 0),
    critical_count       integer NOT NULL DEFAULT 0 CHECK (critical_count >= 0),
    failure_code         text,
    -- sha256 of the outcome (everything above except the ids and times). Equal fingerprints mean the same report.
    fingerprint          text NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{64}$'),
    generated_at         timestamptz NOT NULL,
    UNIQUE (tenant_id, business_date, version),
    CHECK (window_end > window_start),
    CONSTRAINT recon_reports_failed_shape CHECK ((status = 'failed') = (failure_code IS NOT NULL)),
    CONSTRAINT recon_reports_skipped_shape CHECK ((status = 'skipped') = (gateway_check = 'no_gateway')),
    CONSTRAINT recon_reports_failed_gateway CHECK (gateway_check <> 'failed' OR status = 'failed')
);

CREATE INDEX recon_reports_day_idx ON recon_reports (tenant_id, business_date DESC, version DESC);

CREATE TABLE recon_findings (
    id                   bigserial PRIMARY KEY,
    uuid                 uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id            bigint NOT NULL REFERENCES tenants(id),
    report_id            bigint NOT NULL REFERENCES recon_reports(id),
    finding_type         text NOT NULL CHECK (finding_type IN (
        'missing_credit', 'credit_without_captured_payment', 'amount_mismatch', 'metal_mismatch', 'duplicate_credit',
        'refunded_but_credited', 'captured_unrecorded')),
    severity             text NOT NULL CHECK (severity IN ('critical', 'high', 'medium')),
    provider             text NOT NULL CHECK (provider ~ '^[a-z][a-z0-9_]*$'),
    provider_payment_id  text NOT NULL CHECK (provider_payment_id <> ''),
    purchase_uuid        uuid,
    payment_uuid         uuid,
    transaction_uuid     uuid,
    metal                metal_t,
    -- expected is what the gateway says, actual is what we hold. Null when the finding is not about that quantity.
    expected_paise       bigint,
    actual_paise         bigint,
    expected_mg          bigint,
    actual_mg            bigint,
    created_at           timestamptz NOT NULL,
    UNIQUE (report_id, finding_type, provider_payment_id)
);

CREATE INDEX recon_findings_report_idx ON recon_findings (tenant_id, report_id, id);

CREATE FUNCTION forbid_recon_mutation() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION '% is append-only', TG_TABLE_NAME;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER recon_reports_no_change BEFORE UPDATE OR DELETE ON recon_reports
    FOR EACH ROW EXECUTE FUNCTION forbid_recon_mutation();
CREATE TRIGGER recon_reports_no_truncate BEFORE TRUNCATE ON recon_reports
    FOR EACH STATEMENT EXECUTE FUNCTION forbid_recon_mutation();
CREATE TRIGGER recon_findings_no_change BEFORE UPDATE OR DELETE ON recon_findings
    FOR EACH ROW EXECUTE FUNCTION forbid_recon_mutation();
CREATE TRIGGER recon_findings_no_truncate BEFORE TRUNCATE ON recon_findings
    FOR EACH STATEMENT EXECUTE FUNCTION forbid_recon_mutation();

REVOKE UPDATE, DELETE, TRUNCATE ON recon_reports FROM digigold_app;
REVOKE UPDATE, DELETE, TRUNCATE ON recon_findings FROM digigold_app;

ALTER TABLE recon_reports ENABLE ROW LEVEL SECURITY;
ALTER TABLE recon_reports FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON recon_reports
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

ALTER TABLE recon_findings ENABLE ROW LEVEL SECURITY;
ALTER TABLE recon_findings FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON recon_findings
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

-- The job lists the tenants to reconcile. Read only, and only while app.recon_scan is on.
CREATE POLICY recon_scan ON tenants FOR SELECT USING (current_setting('app.recon_scan', true) = 'on');

SELECT changelog.track('recon_reports', 'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('recon_findings', 'uuid', 'tenant_id', '{}', 1);
