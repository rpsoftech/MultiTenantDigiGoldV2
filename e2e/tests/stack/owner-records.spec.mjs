// The owner's records screens against the real api: invoices, reconciliation, fraud review and support.
import http from 'node:http';
import { randomUUID } from 'node:crypto';
import { checkScreen } from '../../lib/a11y.mjs';
import { call, creditAtCounter, nameCustomer, signInCustomer } from '../../lib/api.mjs';
import { SHOP_HOST } from '../../lib/compose.mjs';
import { ownerToken, sql } from '../../lib/owner.mjs';
import { expect, test } from '../../lib/staff.mjs';

const INTERNAL = { status: 500, json: { error: { code: 'internal', message: 'internal error' } } };
const GENERIC = 'Something went wrong. Please try again.';

/** The first bytes of what a download link answers with. */
function fetchStart(url) {
  const { pathname } = new URL(url, `http://${SHOP_HOST}`);
  return new Promise((resolve, reject) => {
    http.get({ host: '127.0.0.1', port: 80, path: pathname, headers: { Host: SHOP_HOST } }, (res) => {
      res.once('data', (d) => resolve(`${res.statusCode} ${d.subarray(0, 4)}`));
      res.on('error', reject);
    }).on('error', reject);
  });
}

test('invoices: view, download, and a credit note only for a reversed sale', async ({ ownerPage: page }) => {
  test.slow();
  await call('PUT', '/v1/admin/invoice-settings', {
    token: await ownerToken(),
    body: { legal_name: 'Browser Test Jewellers', gstin: '24ABCDE1234F1Z5', state_code: '24', address: '1 Test Road, Rajkot', invoice_prefix: 'BT' },
  });
  const customer = await signInCustomer();
  await nameCustomer(customer);
  await creditAtCounter(customer, 100_000);
  const transaction = sql(`SELECT t.uuid FROM transactions t JOIN customers c ON c.id = t.customer_id
    WHERE c.uuid = '${customer.tokens.subject.uuid}'`);
  const invoice = await call('POST', '/v1/invoices', {
    token: customer.tokens.access_token, body: { transaction_uuid: transaction },
  });

  await page.goto('/admin/invoices');
  const row = page.locator(`tr[data-invoice="${invoice.uuid}"]`);
  await expect(row).toContainText(invoice.number);
  await expect(row).toContainText('₹1,000.00');
  await checkScreen(page, 'invoices');

  await row.getByRole('button', { name: 'View' }).click();
  const detail = page.locator('section.detail');
  await expect(detail.getByRole('heading', { name: invoice.number })).toBeVisible();
  await expect(detail).toContainText('Browser Test Jewellers');
  await expect(detail).toContainText('3%');
  await checkScreen(page, 'invoices: one');

  await detail.getByRole('button', { name: 'Make download link' }).click();
  const link = detail.getByRole('link', { name: 'Download PDF' });
  await expect(link).toBeVisible();
  await checkScreen(page, 'invoices: link');
  expect(await fetchStart(await link.getAttribute('href'))).toBe('200 %PDF');
  const download = page.waitForEvent('download');
  await link.click();
  expect((await download).suggestedFilename()).toMatch(/\.pdf$/);

  await detail.getByRole('button', { name: 'Issue credit note' }).click();
  await checkScreen(page, 'invoices: confirm credit note');
  await detail.getByRole('button', { name: 'Yes, issue the credit note' }).click();
  await expect(page.getByRole('alert')).toHaveText('This sale was not reversed, so there is nothing to cancel.');
  await checkScreen(page, 'invoices: not reversed');

  // No route reverses a sale yet, so the reversing entry is written here.
  sql(`INSERT INTO ledger_entries (tenant_id, wallet_id, transaction_id, metal, quantity_mg, amount_paise, reverses_entry_id)
    SELECT e.tenant_id, e.wallet_id, e.transaction_id, e.metal, -e.quantity_mg, -e.amount_paise, e.id FROM ledger_entries e
    JOIN transactions t ON t.id = e.transaction_id WHERE t.uuid = '${transaction}'`);
  await detail.getByRole('button', { name: 'Yes, issue the credit note' }).click();
  await expect(page.getByRole('status')).toContainText('Credit note issued:');
  await expect(detail).toContainText('Cancels invoice');
  await expect(detail).toContainText(invoice.number);
  await checkScreen(page, 'invoices: credit note');
  await page.reload();
  await expect(page.locator('tbody tr').filter({ hasText: 'Credit note' }).first()).toBeVisible();

  await page.route('**/v1/admin/invoices', (route) => route.fulfill(INTERNAL));
  await page.reload();
  await expect(page.getByRole('alert')).toHaveText(GENERIC);
  await checkScreen(page, 'invoices: server error');
});

test('reconciliation: the reports, one with findings, and the versions of a day', async ({ ownerPage: page }) => {
  // Findings need a payment gateway, which the test shop never has, so a later version of a day is written here.
  const uuid = sql(`
    WITH day AS (SELECT (now() AT TIME ZONE 'Asia/Kolkata')::date - 2 AS d),
    report AS (
      INSERT INTO recon_reports (tenant_id, business_date, version, status, gateway_check, vendor_check, provider,
        window_start, window_end, gateway_payments, gateway_captured_paise, finding_count, critical_count, fingerprint, generated_at)
      SELECT :shop, d, 1 + coalesce((SELECT max(version) FROM recon_reports WHERE tenant_id = :shop AND business_date = d), 0),
        'completed', 'checked', 'checked', 'razorpay', d::timestamptz, d::timestamptz + interval '1 day', 1, 123400, 2, 1,
        md5(random()::text) || md5(random()::text), now() FROM day
      RETURNING id, uuid, tenant_id),
    finding AS (
      INSERT INTO recon_findings (tenant_id, report_id, finding_type, severity, provider, provider_payment_id, metal,
        expected_paise, actual_paise, expected_mg, actual_mg, created_at)
      SELECT tenant_id, id, t, s, p, pid, m::metal_t, ep, ap, em, am, now() FROM report, (VALUES
        ('missing_credit', 'critical', 'razorpay', 'pay_test_0001', NULL, 123400::bigint, 0::bigint, NULL::bigint, NULL::bigint),
        ('vendor_order_reversed_sale', 'medium', 'vendor_platform', 'sale:test', 'gold', NULL, NULL, 0, 250)
      ) AS f(t, s, p, pid, m, ep, ap, em, am))
    SELECT uuid FROM report`);

  await page.goto('/admin/reconciliation');
  const row = page.locator(`tr[data-report="${uuid}"]`);
  await expect(row).toContainText('Completed');
  await checkScreen(page, 'reconciliation');

  await row.getByRole('button', { name: 'View' }).click();
  const detail = page.locator('section.detail');
  await expect(detail).toContainText('Paid, but no metal given');
  await expect(detail).toContainText('₹1,234.00');
  await expect(detail).toContainText('Vendor order for a reversed sale');
  await expect(detail).toContainText('0.250 g');
  await checkScreen(page, 'reconciliation: one report');
  await detail.getByRole('button', { name: 'Close' }).click();
  await expect(detail).toHaveCount(0);

  await row.getByRole('button', { name: 'All versions' }).click();
  const versions = page.locator('section.versions');
  await expect(versions.getByRole('listitem').filter({ hasText: 'Skipped' })).not.toHaveCount(0);
  await checkScreen(page, 'reconciliation: versions');

  await page.getByLabel('From').fill('2000-01-01');
  await page.getByLabel('To').fill('2000-01-02');
  await page.getByRole('button', { name: 'Show' }).click();
  await expect(page.getByText('No reports for these days.')).toBeVisible();
  await checkScreen(page, 'reconciliation: no reports');

  await page.route('**/v1/admin/reconciliation/reports?*', (route) => route.fulfill(INTERNAL));
  await page.getByRole('button', { name: 'Show' }).click();
  await expect(page.getByRole('alert')).toHaveText(GENERIC);
  await checkScreen(page, 'reconciliation: server error');
});

test.describe('fraud review', () => {
  let original;
  test.beforeEach(async () => {
    original = (await call('GET', '/v1/admin/fraud/settings', { token: await ownerToken() })).settings;
  });
  // The other tests move money fast and often: the limits from before come back.
  test.afterEach(async () => {
    await call('PUT', '/v1/admin/fraud/settings', { token: await ownerToken(), body: { settings: original, note: 'restored' } });
  });

  /** The open flag raised on a customer who moved money twice within the window. */
  async function flagFor(customer) {
    const uuid = customer.tokens.subject.uuid;
    let found;
    await expect(async () => {
      const { items } = await call('GET', '/v1/admin/fraud/flags?status=open', { token: await ownerToken() });
      found = items.find((f) => f.customer_uuid === uuid);
      expect(found).toBeTruthy();
    }).toPass({ timeout: 30_000 });
    return found;
  }

  test('limits are saved and flags are decided', async ({ ownerPage: page }) => {
    test.slow();
    await page.goto('/admin/fraud');
    const count = page.getByLabel('Transactions allowed in the window');
    await expect(count).toBeVisible();
    await checkScreen(page, 'fraud');

    const save = page.getByRole('button', { name: 'Save limits' });
    await count.fill('0');
    await save.click();
    await expect(page.getByRole('alert')).toContainText('Check this value:');
    await checkScreen(page, 'fraud: bad limit');

    await count.fill('1');
    await page.getByLabel('Hold a request over the daily limit').uncheck();
    await page.getByLabel('Hold an unusual request').uncheck();
    const note = `test ${randomUUID().slice(0, 8)}`;
    await page.getByLabel('Why the change (optional)').fill(note);
    await save.click();
    await expect(page.getByRole('status')).toHaveText('Limits saved.');
    await checkScreen(page, 'fraud: limits saved');
    await page.reload();
    await expect(count).toHaveValue('1');
    await expect(page.locator('ul.history')).toContainText(note);
    await expect(page.getByLabel('Hold an unusual request')).not.toBeChecked();

    const flags = [];
    for (let i = 0; i < 2; i++) {
      const customer = await signInCustomer();
      await creditAtCounter(customer, 100_000);
      await creditAtCounter(customer, 100_000);
      // The limits are looked at when the customer asks to redeem.
      await call('POST', '/v1/withdrawals', {
        token: customer.tokens.access_token, key: randomUUID(), body: { metal: 'gold', quantity_mg: 10, payout_type: 'cash' },
      });
      flags.push(await flagFor(customer));
    }

    await page.reload();
    const item = (f) => page.locator(`li[data-flag="${f.uuid}"]`);
    await item(flags[0]).getByRole('button').click();
    await expect(page.getByRole('heading', { name: 'Many transactions in a short time' })).toBeVisible();
    await checkScreen(page, 'fraud: one flag');
    await page.getByRole('button', { name: 'False alarm' }).click();
    await expect(page.getByRole('alert')).toHaveText('Write a note first.');
    await page.getByLabel('Note', { exact: false }).first().fill('Known customer');
    await page.getByRole('button', { name: 'False alarm' }).click();
    await expect(page.locator('dd.status')).toHaveText('False alarm');
    await expect(page.locator('.resolution')).toContainText('Known customer');
    await checkScreen(page, 'fraud: dismissed');
    await page.getByRole('button', { name: /back/i }).click();
    await expect(item(flags[0])).toHaveCount(0);
    await page.reload();
    await page.getByLabel('Status').selectOption('dismissed');
    await expect(item(flags[0])).toHaveCount(1);

    // Decided elsewhere while it is open here.
    await page.getByLabel('Status').selectOption('open');
    await item(flags[1]).getByRole('button').click();
    await call('POST', `/v1/admin/fraud/flags/${flags[1].uuid}/resolve`, {
      token: await ownerToken(), body: { resolution: 'dismissed', note: 'elsewhere' },
    });
    await page.locator('#fr-note').fill('late');
    await page.getByRole('button', { name: 'Confirm fraud' }).click();
    await expect(page.getByRole('alert')).toHaveText('Someone else already closed this flag.');
    await expect(page.locator('dd.status')).toHaveText('False alarm');
    await checkScreen(page, 'fraud: already decided');
  });
});

test('support: answer a customer, send to the platform and write to it', async ({ ownerPage: page }) => {
  test.slow();
  const customer = await signInCustomer();
  const subject = `Where is my gold ${randomUUID().slice(0, 8)}`;
  const ticket = await call('POST', '/v1/support/tickets', {
    token: customer.tokens.access_token, key: randomUUID(), body: { subject, body: 'I paid at the counter.' },
  });

  // The owner may open only a few tickets an hour and messages every ten minutes: earlier runs' are made older.
  sql(`UPDATE support_tickets SET created_at = created_at - interval '2 hours'
    WHERE tenant_id = :shop AND raised_by_staff_uuid IS NOT NULL`);
  // Messages are append only. Triggers are off for this one statement, in this throwaway database only.
  sql(`SET session_replication_role = replica; UPDATE support_ticket_messages SET created_at = created_at - interval '2 hours' WHERE tenant_id = :shop`);
  await page.goto('/admin/support');
  const row = page.locator(`li[data-row="${ticket.uuid}"]`);
  await expect(row).toContainText('Open');
  await checkScreen(page, 'support');
  await row.getByRole('button', { name: subject }).click();
  const thread = page.locator(`article[data-ticket="${ticket.uuid}"]`);
  await expect(thread).toContainText('I paid at the counter.');
  await checkScreen(page, 'support: a ticket');

  await thread.getByLabel('Your reply').fill('We are looking.');
  await thread.getByRole('button', { name: 'Send reply' }).click();
  await expect(thread).toContainText('We are looking.');
  await expect(thread.getByLabel('Your reply')).toHaveValue('');
  await thread.getByRole('button', { name: 'Mark resolved' }).click();
  await expect(thread.locator('.state')).toHaveText('Resolved');
  await thread.getByRole('button', { name: 'Reopen' }).click();
  await expect(thread.locator('.state')).toHaveText('Open');

  const escalate = page.locator('form.escalate');
  await escalate.getByRole('button', { name: 'Send to the platform' }).click();
  await expect(page.getByRole('alert')).toHaveText('Fill in every field that is not optional.');
  await checkScreen(page, 'support: missing fields');
  await escalate.getByLabel('Subject').fill(`Help with ${subject}`);
  await escalate.getByLabel('Your note to the platform').fill('Please check.');
  await escalate.getByLabel('I paid at the counter.').check();
  await escalate.getByRole('button', { name: 'Send to the platform' }).click();
  await expect(page.locator('.escalated')).toBeVisible();
  await checkScreen(page, 'support: escalated');

  await page.reload();
  await row.getByRole('button', { name: subject }).click();
  await expect(thread).toContainText('We are looking.');
  await expect(page.locator('.escalated')).toBeVisible();

  await page.getByLabel('Which tickets').selectOption('platform');
  const sent = page.locator('li[data-row]').filter({ hasText: `Help with ${subject}` });
  await expect(sent).toHaveCount(1);
  await sent.getByRole('button').click();
  await expect(page.locator('article[data-ticket]')).toContainText('I paid at the counter.');

  const write = page.locator('form.new-ticket');
  const question = `Question ${randomUUID().slice(0, 8)}`;
  await write.getByLabel('Subject').fill(question);
  await write.getByLabel('Message').fill('How do I add a metal?');
  await write.getByRole('button').click();
  await expect(page.locator('li[data-row]').filter({ hasText: question })).toHaveCount(1);
  await expect(write.getByLabel('Subject')).toHaveValue('');
  await checkScreen(page, 'support: written to the platform');

  // Closed elsewhere while it is open here.
  await page.getByLabel('Which tickets').selectOption('tenant');
  await row.getByRole('button', { name: subject }).click();
  await call('POST', `/v1/support/tickets/${ticket.uuid}/status`, { token: await ownerToken(), body: { status: 'closed' } });
  await thread.getByLabel('Your reply').fill('Late reply');
  await thread.getByRole('button', { name: 'Send reply' }).click();
  await expect(page.getByRole('alert')).toHaveText('This ticket is closed. Open a new one.');
  await checkScreen(page, 'support: closed elsewhere');
});
