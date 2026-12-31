-- 0006_schema_gaps.sql
-- Three schema gaps found in review.
--
--   * A ledger entry can be reversed at most once.
--   * payments no longer names one payment provider in its columns, so a second provider needs no migration.
--   * The uuidv7 default for new tables is a convention only (see README.md): nothing here changes an old table.

-- A reversal points at the entry it corrects. Two reversals of one entry would pay the correction out twice.
-- The ledger code checks first and answers ErrAlreadyReversed; this index is the guard that holds under any race.
CREATE UNIQUE INDEX ledger_entries_reverses_once ON ledger_entries (reverses_entry_id)
    WHERE reverses_entry_id IS NOT NULL;

-- Provider neutral payment references. Existing rows were all created for Razorpay.
ALTER TABLE payments DROP CONSTRAINT payments_razorpay_order_id_key;
ALTER TABLE payments DROP CONSTRAINT payments_razorpay_payment_id_key;
ALTER TABLE payments RENAME COLUMN razorpay_order_id TO provider_order_id;
ALTER TABLE payments RENAME COLUMN razorpay_payment_id TO provider_payment_id;
-- A constant default fills existing rows without rewriting the table. The default is dropped at once: every new
-- payment must name its provider, a short lowercase name such as razorpay.
ALTER TABLE payments ADD COLUMN provider text NOT NULL DEFAULT 'razorpay';
ALTER TABLE payments ALTER COLUMN provider DROP DEFAULT;
ALTER TABLE payments ADD CONSTRAINT payments_provider_format CHECK (provider ~ '^[a-z][a-z0-9_]*$');
-- A reference is unique within its provider, across tenants on purpose: a gateway issues every order and payment id
-- once, and a webhook that carries only the provider id must resolve to exactly one payment. tenant_id is left out
-- of the key so that stays true. NULL references (not yet issued) never collide.
ALTER TABLE payments ADD CONSTRAINT payments_provider_order_key UNIQUE (provider, provider_order_id);
ALTER TABLE payments ADD CONSTRAINT payments_provider_payment_key UNIQUE (provider, provider_payment_id);
