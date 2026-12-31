// Whole journeys of metal: bought online, redeemed at the counter, credited at the counter. Each ends on what the
// customer sees of their own balance.
import { checkScreen } from '../../lib/a11y.mjs';
import { codeFrom, signInCustomer } from '../../lib/api.mjs';
import { connectGateway, disconnectGateway, KEY_ID, standInCheckout } from '../../lib/gateway.mjs';
import { richCustomer, useSessions } from '../../lib/screens.mjs';
import { expect, signInStaff, test } from '../../lib/staff.mjs';

/** The customer's own balance and passbook, read from the server again. */
async function expectVault(page, gold, entries) {
  await page.goto('/vault');
  await expect(page.getByRole('definition')).toHaveText([gold, '0.000 g']);
  const rows = page.getByRole('row').filter({ hasText: /Bought|Redeemed/ });
  await expect(rows).toHaveCount(entries.length);
  for (const [kind, weight] of entries) await expect(rows.filter({ hasText: kind })).toContainText(weight);
}

test.describe('buying online', () => {
  test.beforeEach(connectGateway);
  test.afterEach(disconnectGateway);

  async function lockPrice(page) {
    const customer = await signInCustomer();
    await useSessions(page, { customer });
    await page.goto('/buy');
    await page.getByLabel('Amount in rupees').fill('7416');
    await page.getByRole('button', { name: 'Get price' }).click();
    await expect(page.getByText('1.000 g')).toBeVisible();
  }

  test('buy: a price, the checkout, and the gold in the wallet', async ({ page }) => {
    const opened = [];
    await standInCheckout(page, (options) => (opened.push(options), opened.length === 1 ? 'dismiss' : 'pay'));
    await lockPrice(page);
    const pay = page.getByRole('button', { name: 'Confirm and pay' });
    // The countdown keeps a status of its own for screen readers.
    const status = page.locator('p[role="status"]:not(.sr-only)');

    await pay.click();
    await expect(status).toContainText('The payment was not completed.');
    await checkScreen(page, 'buy: checkout closed');
    await pay.click();
    await expect(status).toContainText('Payment received. Done. Your balance is now 1.000 g');
    await checkScreen(page, 'buy: paid');

    // The second try paid the same order, for what the server priced, with the shop's own key.
    const [first, second] = opened;
    expect(first).toEqual({ key: KEY_ID, order_id: expect.stringMatching(/^order_e2e/), amount: 741600, currency: 'INR' });
    expect(second).toEqual(first);
    await expectVault(page, '1.000 g', [['Bought online', '1.000 g']]);
  });

  test('buy: a proof the gateway did not sign credits nothing', async ({ page }) => {
    await standInCheckout(page, () => 'forge');
    await lockPrice(page);
    await page.getByRole('button', { name: 'Confirm and pay' }).click();
    await expect(page.getByRole('alert')).toBeVisible();
    await expect(page.getByText('Payment received.')).toHaveCount(0);
    await checkScreen(page, 'buy: proof refused');
    await expectVault(page, '0.000 g', []);
  });
});

test('withdrawal: asked by the customer, finished by staff, gone from the balance', async ({ page }) => {
  const customer = await richCustomer();
  await useSessions(page, { customer, staff: await signInStaff() });
  await page.goto('/withdraw');
  await page.getByLabel('Quantity in grams').fill('0.2');
  await page.getByRole('button', { name: 'Get code' }).click();
  await expect(page.locator('.cs-otp')).toHaveText(/^\d{6}$/);
  const otp = await page.locator('.cs-otp').innerText();
  // Asking takes nothing.
  await expectVault(page, '1.348 g', [['Bought at the counter', '1.348 g']]);

  await page.goto('/admin/withdrawals');
  const mine = page.locator('section[data-withdrawal]').filter({ hasText: customer.phone });
  await mine.getByRole('button', { name: 'Accept' }).click();
  await mine.getByLabel('Code from the customer').fill(otp);
  await mine.getByRole('button', { name: 'Complete and debit' }).click();
  await expect(page.locator('.receipt')).toContainText('1.148 g');
  await expect(mine).toHaveCount(0);

  await expectVault(page, '1.148 g', [['Bought at the counter', '1.348 g'], ['Redeemed', '0.200 g']]);
  await checkScreen(page, 'vault: after a withdrawal');
});

test('counter credit: entered by staff, seen by the customer', async ({ page }) => {
  const customer = await signInCustomer();
  await useSessions(page, { customer, staff: await signInStaff() });
  await expectVault(page, '0.000 g', []);

  await page.goto('/admin/counter');
  await page.getByLabel('Customer phone number').fill(customer.phone);
  await page.getByRole('button', { name: 'Find customer' }).click();
  await expect(page.locator('dl.match')).toBeVisible();
  await page.getByLabel('Value of metal in rupees').fill('1000');
  const send = page.getByRole('button', { name: 'Send code to customer' });
  const { otp } = await codeFrom(customer.phone, 'counter_credit', () => send.click());
  await page.getByLabel('Code from the customer').fill(otp);
  await page.getByRole('button', { name: 'Confirm and credit' }).click();
  await expect(page.locator('.status')).toHaveText('Confirmed');

  await expectVault(page, '0.134 g', [['Bought at the counter', '0.134 g']]);
});
