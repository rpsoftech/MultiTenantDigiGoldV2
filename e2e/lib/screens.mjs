// Data for the counter desk and customer account screen tests.
import { randomUUID } from 'node:crypto';
import { call, codeFrom, signInCustomer } from './api.mjs';
import { compose, SHOP_HOST } from './compose.mjs';
import { signInStaff } from './staff.mjs';

export const psql = (sql) =>
  compose(['exec', '-T', 'postgres', 'psql', '-v', 'ON_ERROR_STOP=1', '-q', '-t', '-A', '-U', 'digigold', '-d', 'digigold'], {
    input: sql,
    stdio: ['pipe', 'pipe', 'inherit'],
  }).trim();

/** A new customer with gold bought at the counter, and the transaction that bought it. */
export async function richCustomer(amountPaise = 1_000_000) {
  const customer = await signInCustomer();
  const { access_token: token } = await signInStaff();
  const body = { customer_uuid: customer.tokens.subject.uuid, metal: 'gold', amount_paise: amountPaise };
  const { result, otp } = await codeFrom(customer.phone, 'counter_credit', () =>
    call('POST', '/v1/counter/credits', { token, key: `e2e-${randomUUID()}`, body }),
  );
  const done = await call('POST', `/v1/counter/credits/${result.uuid}/confirm`, { token, body: { otp } });
  return { ...customer, transaction: done.transaction_uuid };
}

/** Puts a customer session, and a staff one when given, into the page before its first script runs. */
export function useSessions(page, { customer, staff }) {
  return page.addInitScript(
    ([c, s]) => {
      if (window.name) return;
      if (c) sessionStorage.setItem('dg.customer.session', c);
      if (s) sessionStorage.setItem('dg.staff.session', s);
      window.name = 'seeded';
    },
    [customer && JSON.stringify(customer.tokens), staff && JSON.stringify(staff)],
  );
}

/** The api has no route that publishes terms, and KYC cannot start without them. */
export const publishTerms = () =>
  psql("INSERT INTO terms_versions (version, body_url) VALUES ('e2e-1', 'https://example.test/terms') ON CONFLICT (version) DO NOTHING");

/** Saves the shop's invoice details when they were never set: no invoice can be issued without them. */
export async function ensureInvoiceDetails() {
  const { access_token: token } = await signInStaff();
  try {
    await call('GET', '/v1/admin/invoice-settings', { token });
  } catch (e) {
    if (!e.message.includes('HTTP 404')) throw e;
    const body = { legal_name: 'Browser Test Shop', gstin: '24ABCDE1234F1Z5', state_code: '24', address: '1 Test Road', invoice_prefix: 'BT' };
    await call('PUT', '/v1/admin/invoice-settings', { token, body });
  }
}

/**
 * Copies the customer's counter purchase into the middle of last month. A statement covers ended months only and the
 * api cannot backdate. Rows are only added: the ledger stays append only.
 */
export function backdatePurchase(transaction) {
  return psql(`
    BEGIN;
    SELECT set_config('app.tenant_id', t.id::text, true) FROM tenants t JOIN tenant_domains d ON d.tenant_id = t.id
     WHERE d.domain = '${SHOP_HOST}';
    WITH src AS (SELECT * FROM transactions WHERE uuid = '${transaction}'),
    tx AS (
      INSERT INTO transactions (tenant_id, customer_id, wallet_id, type, status, payment_mode, amount_paise, quantity_mg,
        rate_paise_g, ip, idempotency_key, created_by_staff, created_at, completed_at)
      SELECT tenant_id, customer_id, wallet_id, type, status, payment_mode, amount_paise, quantity_mg, rate_paise_g, ip,
        'e2e-back-' || uuid, created_by_staff, m, m FROM src, (SELECT date_trunc('month', now()) - interval '15 days' AS m) AS x
      RETURNING *
    )
    INSERT INTO ledger_entries (tenant_id, wallet_id, transaction_id, metal, quantity_mg, amount_paise, created_at)
    SELECT tx.tenant_id, tx.wallet_id, tx.id, 'gold', tx.quantity_mg, tx.amount_paise, tx.created_at FROM tx;
    COMMIT;
    SELECT to_char(date_trunc('month', now()) - interval '15 days', 'YYYY-MM');
  `).split('\n').at(-1);
}
