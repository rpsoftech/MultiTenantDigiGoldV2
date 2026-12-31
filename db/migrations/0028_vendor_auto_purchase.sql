-- Vendor auto-purchase. A sale priced dynamically must be bought from the vendor, so the shop carries no rate risk.
-- vendor_orders (0001, unused until now) becomes the queue and the record of those purchases.
--
--   * The row is written by a trigger on transactions, in the same database transaction as the sale. Every way of
--     selling metal goes through transactions, so no buy path can forget it, and a sale that rolls back leaves none.
--     Sales priced "fixed" make none: the shop bears that risk by choice.
--   * The worker (job vendor.orders) calls the vendor outside any transaction, with a key built from the sale's uuid,
--     so a repeated call returns the same vendor order.
--   * status: pending (not bought yet, being retried), confirmed (the vendor sold it), failed (the vendor refused the
--     request itself; staff must act).
--   * Sales made before this migration get no row: buying them now would be at today's rate.

ALTER TABLE vendor_orders
    ALTER COLUMN vendor_rate_paise_g DROP NOT NULL,      -- known when the vendor answers
    ADD COLUMN transaction_uuid    uuid NOT NULL,
    ADD COLUMN vendor_amount_paise bigint CHECK (vendor_amount_paise >= 0),
    ADD COLUMN attempts            integer NOT NULL DEFAULT 0,
    ADD COLUMN next_attempt_at     timestamptz NOT NULL,
    ADD COLUMN lease_until         timestamptz,
    ADD COLUMN last_error          text,
    ADD COLUMN delay_audited_at    timestamptz,          -- when the delay was put in the audit log
    ADD COLUMN confirmed_at        timestamptz,
    ADD COLUMN updated_at          timestamptz NOT NULL DEFAULT now(),
    ADD CONSTRAINT vendor_orders_quantity CHECK (quantity_mg > 0),
    ADD CONSTRAINT vendor_orders_confirmed_shape CHECK (status <> 'confirmed'
        OR (vendor_ref IS NOT NULL AND vendor_rate_paise_g IS NOT NULL AND vendor_amount_paise IS NOT NULL AND confirmed_at IS NOT NULL));

CREATE INDEX vendor_orders_due ON vendor_orders (next_attempt_at) WHERE status = 'pending';

CREATE FUNCTION vendor_order_for_sale() RETURNS trigger AS $$
BEGIN
    INSERT INTO vendor_orders (tenant_id, transaction_id, transaction_uuid, metal, quantity_mg, next_attempt_at, created_at, updated_at)
    SELECT NEW.tenant_id, NEW.id, NEW.uuid, q.metal, NEW.quantity_mg, NEW.created_at, NEW.created_at, NEW.created_at
    FROM rate_quotes q
    WHERE q.id = NEW.quote_id AND q.price_mode = 'dynamic';
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER transactions_vendor_order AFTER INSERT ON transactions
    FOR EACH ROW WHEN (NEW.type IN ('buy_online', 'buy_counter', 'sip_buy') AND NEW.status = 'completed')
    EXECUTE FUNCTION vendor_order_for_sale();

-- What was bought never changes, and a bought order is final.
CREATE FUNCTION vendor_order_guard() RETURNS trigger AS $$
BEGIN
    IF OLD.status = 'confirmed'
       OR (NEW.tenant_id, NEW.transaction_id, NEW.transaction_uuid, NEW.metal, NEW.quantity_mg)
          IS DISTINCT FROM (OLD.tenant_id, OLD.transaction_id, OLD.transaction_uuid, OLD.metal, OLD.quantity_mg) THEN
        RAISE EXCEPTION 'vendor_orders: a confirmed order and the sale of an order cannot change'
            USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER vendor_orders_guard BEFORE UPDATE ON vendor_orders
    FOR EACH ROW EXECUTE FUNCTION vendor_order_guard();

REVOKE DELETE, TRUNCATE ON vendor_orders FROM digigold_app;

-- The worker finds due orders across tenants: only while it says so, and only to read them.
CREATE POLICY vendor_order_scan ON vendor_orders FOR SELECT
    USING (current_setting('app.vendor_order_scan', true) = 'on');

-- Each shop has its own credential at the vendor platform, stored like its other provider credentials.
ALTER TABLE provider_configs DROP CONSTRAINT provider_configs_kind_check;
ALTER TABLE provider_configs ADD CONSTRAINT provider_configs_kind_check
    CHECK (kind IN ('payment', 'whatsapp', 'sms', 'email', 'erp', 'vendor'));
