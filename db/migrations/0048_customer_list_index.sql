-- 0048_customer_list_index.sql
-- The shop's customer list is read newest first in keyset pages of (created_at, uuid).

CREATE INDEX customers_joined ON customers (tenant_id, created_at DESC, uuid DESC);
