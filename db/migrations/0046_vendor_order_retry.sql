-- The owner can see waiting and failed vendor orders and send a failed one again.
--   * retry_key is the Idempotency-Key of the last staff retry of the order. The same retry sent again does nothing,
--     even when the order it restarted has failed since. It is not the key towards the vendor, which never changes.
--   * last_error_code says why the last try did not buy, in a word that is safe to show. last_error stays for operators.

ALTER TABLE vendor_orders
    ADD COLUMN retry_key       text,
    ADD COLUMN last_error_code text;

-- The orders the shop still has to watch, newest first. Confirmed orders, nearly all of them, are left out.
CREATE INDEX vendor_orders_open ON vendor_orders (tenant_id, created_at DESC, id DESC) WHERE status <> 'confirmed';
