-- The Idempotency-Key of the last staff retry of a payment's refund. The same retry sent again does nothing, even when
-- the refund it started has failed since.
ALTER TABLE purchase_payments ADD COLUMN retry_key text;
