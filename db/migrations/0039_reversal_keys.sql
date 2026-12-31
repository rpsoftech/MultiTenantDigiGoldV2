-- 0039_reversal_keys.sql
-- The owner can reverse a wrong credit (issue #192). The request carries an idempotency key, kept on the reversing
-- entry it wrote, so a repeated request finds that entry. The ledger stays append only: the key is set on insert.

ALTER TABLE ledger_entries ADD COLUMN reversal_key text;
ALTER TABLE ledger_entries ADD CONSTRAINT ledger_entries_reversal_key_only_on_reversals
    CHECK (reversal_key IS NULL OR reverses_entry_id IS NOT NULL);
CREATE UNIQUE INDEX ledger_entries_reversal_key ON ledger_entries (tenant_id, reversal_key)
    WHERE reversal_key IS NOT NULL;

-- The shape of a logged table changed: a new schema version for the change log.
SELECT changelog.track('ledger_entries', 'uuid', 'tenant_id', '{}', 2);
