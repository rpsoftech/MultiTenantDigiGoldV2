import { randomUUID } from 'node:crypto';
import { checkScreen } from '../../lib/a11y.mjs';
import { call, creditAtCounter, nameCustomer, signInCustomer } from '../../lib/api.mjs';
import { addStaff, istDate } from '../../lib/shop-staff.mjs';
import { expect, signInStaff, test, useStaffSession } from '../../lib/staff.mjs';

const alert = (page) => page.getByRole('alert');
const masked = (phone) => `******${phone.slice(-4)}`;

/** A customer with a name, a counter credit and a savings plan. */
async function busyCustomer() {
  const customer = await signInCustomer();
  await nameCustomer(customer);
  await creditAtCounter(customer, 100_000);
  const token = customer.tokens.access_token;
  // The last minute of the day, so no debit is planned while the test runs; the plan is cancelled after it.
  const plan = await call('POST', '/v1/sips', {
    token, key: `e2e-${randomUUID()}`, body: { metal: 'gold', frequency: 'daily', run_time: '23:59', amount_paise: 10_000 },
  });
  const done = () => call('POST', `/v1/sips/${plan.uuid}/cancel`, { token });
  return { ...customer, uuid: customer.tokens.subject.uuid, done };
}

test('the owner finds a customer, opens their page and asks for the number', async ({ ownerPage: page }) => {
  const customer = await busyCustomer();
  await page.goto('/admin/customers');
  await page.getByLabel('Whole phone number').fill(customer.phone);
  await page.getByRole('button', { name: 'Show', exact: true }).click();
  const rows = page.locator('tr[data-customer]');
  await expect(rows).toHaveCount(1);
  await expect(rows).toContainText(masked(customer.phone));
  await expect(rows).not.toContainText(customer.phone);
  await checkScreen(page, 'customers');

  await rows.getByRole('link', { name: 'Asha Patil' }).click();
  await expect(page).toHaveURL(new RegExp(`/admin/customers/${customer.uuid}$`));
  await expect(page.locator('dd.phone')).toHaveText(masked(customer.phone));
  await expect(page.locator('section.transactions tr[data-transaction]')).toHaveCount(1);
  await expect(page.locator('section.plans li')).toContainText('Active');
  await expect(page.locator('section.withdrawals')).toContainText('No withdrawal requests.');
  await expect(page.getByRole('heading', { name: 'Fraud flags' })).toBeVisible();
  await checkScreen(page, 'customer');

  await page.getByRole('button', { name: 'Show full phone number' }).click();
  await expect(page.locator('dd.phone')).toHaveText(customer.phone);
  await checkScreen(page, 'customer: number shown');
  await customer.done();
});

test('the transaction list filters and links to the customer', async ({ ownerPage: page }) => {
  const customer = await busyCustomer();
  await page.goto('/admin/transactions');
  const rows = page.locator('tr[data-transaction]');
  const mine = rows.filter({ has: page.locator(`a[href="/admin/customers/${customer.uuid}"]`) });
  await expect(mine).toHaveCount(1);
  await expect(mine).toContainText('Counter buy');
  await checkScreen(page, 'transactions: list');

  await page.getByLabel('Show from').fill(istDate(-1));
  await page.getByRole('button', { name: 'Show', exact: true }).click();
  await expect(page.getByText('No movements match.')).toBeVisible();
  await checkScreen(page, 'transactions: nothing matches');

  await page.getByLabel('Show from').fill(istDate(0));
  await page.getByLabel('Metal').selectOption('gold');
  await page.getByRole('button', { name: 'Show', exact: true }).click();
  await mine.getByRole('link', { name: 'Asha Patil' }).click();
  await expect(page.getByRole('heading', { name: 'Customer', exact: true })).toBeVisible();
  await customer.done();
});

test('the accountant reads a customer without the full number', async ({ page }) => {
  const customer = await signInCustomer();
  const accountant = await addStaff('accountant');
  await useStaffSession(page, await signInStaff(accountant.email, accountant.password));
  await page.goto(`/admin/customers/${customer.tokens.subject.uuid}`);
  await expect(page.locator('dd.phone')).toHaveText(masked(customer.phone));
  await expect(page.getByRole('button', { name: 'Show full phone number' })).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Fraud flags' })).toHaveCount(0);
  await expect(alert(page)).toHaveCount(0);
  await checkScreen(page, 'customer: accountant');
});

test('counter staff do not read the customer list', async ({ page }) => {
  const counter = await addStaff('counter_staff');
  await useStaffSession(page, await signInStaff(counter.email, counter.password));
  await page.goto('/admin/customers');
  await expect(alert(page)).toHaveText('Only the shop owner and the accountant can see customers.');
  await expect(page.getByRole('navigation').getByRole('link', { name: 'Customers' })).toHaveCount(0);
  await checkScreen(page, 'customers: counter staff');
});
