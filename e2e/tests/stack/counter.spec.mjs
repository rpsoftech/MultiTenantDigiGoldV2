import { randomUUID } from 'node:crypto';
import { checkScreen } from '../../lib/a11y.mjs';
import { call, clearRateLimits, codeFrom, newPhone, signInCustomer } from '../../lib/api.mjs';
import { OWNER_EMAIL, OWNER_PASSWORD } from '../../lib/compose.mjs';
import { richCustomer, useSessions } from '../../lib/screens.mjs';
import { expect, signInStaff, test } from '../../lib/staff.mjs';

const wrong = (otp) => (otp === '000000' ? '111111' : '000000');

test('counter: a signed out visitor signs in and comes back', async ({ page }) => {
  clearRateLimits();
  await page.goto('/admin/withdrawals');
  await expect(page).toHaveURL(/\/admin\/login\?return=%2Fadmin%2Fwithdrawals$/);
  await page.goto('/admin/counter');
  await expect(page).toHaveURL(/\/admin\/login\?return=%2Fadmin%2Fcounter$/);
  await page.getByLabel('Email').fill(OWNER_EMAIL);
  await page.getByLabel('Password').fill(OWNER_PASSWORD);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page).toHaveURL(/\/admin\/counter$/);
  await expect(page.getByRole('heading', { name: 'Counter credit' })).toBeVisible();
});

test('counter credit: code to the customer, confirm, and find it again', async ({ ownerPage: page }) => {
  const customer = await signInCustomer();
  await page.goto('/admin/counter');
  await expect(page.getByRole('heading', { name: 'Counter credit' })).toBeVisible();
  await checkScreen(page, 'counter');

  const phone = page.getByLabel('Customer phone number');
  const find = page.getByRole('button', { name: 'Find customer' });
  const amount = page.getByLabel('Value of metal in rupees');
  const send = page.getByRole('button', { name: 'Send code to customer' });
  const alert = page.getByRole('alert');
  await send.click();
  await expect(alert).toHaveText('Find the customer first.');
  await phone.fill('9000000001'); // a number nobody signed in with
  await amount.fill('1000');
  await find.click();
  await expect(alert).toHaveText('No customer with this phone number at this shop.');
  await checkScreen(page, 'counter: unknown customer');

  await phone.fill(customer.phone);
  await find.click();
  await expect(page.locator('dl.match')).toBeVisible();
  const { otp } = await codeFrom(customer.phone, 'counter_credit', () => send.click());
  const status = page.locator('.status');
  await expect(status).toHaveText('Waiting for code');
  await expect(page.locator('.payable')).toHaveText('₹1,000.00');
  await checkScreen(page, 'counter: waiting for code');

  const code = page.getByLabel('Code from the customer');
  const confirm = page.getByRole('button', { name: 'Confirm and credit' });
  await code.fill(wrong(otp));
  await confirm.click();
  await expect(alert).toHaveText('That code is wrong or has expired.');
  await checkScreen(page, 'counter: wrong code');
  await code.fill(otp);
  await confirm.click();
  await expect(status).toHaveText('Confirmed');
  // 1,000.00 at 7,416.00 a gram.
  await expect(page.locator('.cs-rows')).toContainText('Wallet balance now0.134 g');
  await checkScreen(page, 'counter: confirmed');
  const creditId = await page.locator('.cs-rows dd').first().innerText();

  await page.reload();
  await page.getByLabel('Credit ID').fill(creditId);
  await page.getByRole('button', { name: 'Show' }).click();
  await expect(status).toHaveText('Confirmed');
  await page.getByRole('button', { name: 'New credit' }).click();
  await page.getByLabel('Credit ID').fill(randomUUID());
  await page.getByRole('button', { name: 'Show' }).click();
  await expect(alert).toHaveText('Not found at this shop.');
});

test('counter credit: cancel, and a value the server refuses', async ({ ownerPage: page }) => {
  const customer = await signInCustomer();
  await page.goto('/admin/counter');
  await page.getByLabel('Customer phone number').fill(customer.phone);
  await page.getByRole('button', { name: 'Find customer' }).click();
  await expect(page.locator('dl.match')).toBeVisible();
  const amount = page.getByLabel('Value of metal in rupees');
  const send = page.getByRole('button', { name: 'Send code to customer' });
  await amount.fill('200000');
  await send.click();
  await expect(page.getByRole('alert')).toHaveText('The customer must complete identity checks for this amount.');

  await amount.fill('500');
  await page.getByLabel('Counter discount').fill('10');
  await send.click();
  await expect(page.locator('.payable')).toHaveText('₹490.00');
  await page.getByRole('button', { name: 'Cancel credit' }).click();
  await expect(page.locator('.status')).toHaveText('Cancelled');
  await page.getByRole('button', { name: 'Refresh' }).click();
  await expect(page.locator('.status')).toHaveText('Cancelled');
  await checkScreen(page, 'counter: cancelled');
});

test('counter: a walk-in customer is added with a code to the phone, then credited', async ({ ownerPage: page }) => {
  clearRateLimits();
  const number = newPhone();
  await page.goto('/admin/counter');
  await page.getByLabel('Customer phone number').fill(number);
  await page.getByRole('button', { name: 'Find customer' }).click();
  await page.getByRole('button', { name: 'Add customer' }).click();
  await page.getByLabel('First name').fill('Asha');
  await page.getByLabel('Last name').fill('Patil');
  const { otp } = await codeFrom(number, 'counter_customer', () =>
    page.getByRole('button', { name: 'Send code to new customer' }).click(),
  );
  await checkScreen(page, 'counter: new customer code');
  await page.getByLabel('Code from the new customer').fill(wrong(otp));
  await page.getByRole('button', { name: 'Confirm code and add' }).click();
  await expect(page.getByRole('alert')).toHaveText('That code is wrong or has expired.');
  await page.getByLabel('Code from the new customer').fill(otp);
  await page.getByRole('button', { name: 'Confirm code and add' }).click();
  await expect(page.locator('dl.match')).toContainText('A*** P***');

  await page.getByLabel('Value of metal in rupees').fill('1000');
  const credit = await codeFrom(number, 'counter_credit', () => page.getByRole('button', { name: 'Send code to customer' }).click());
  await page.getByLabel('Code from the customer').fill(credit.otp);
  await page.getByRole('button', { name: 'Confirm and credit' }).click();
  await expect(page.locator('.status')).toHaveText('Confirmed');
});

/** The customer asks on /withdraw and the code is read from the screen, as at a real counter. */
async function askToRedeem(page, grams) {
  await page.goto('/withdraw');
  await page.getByLabel('Quantity in grams').fill(grams);
  await page.getByRole('button', { name: 'Get code' }).click();
  await expect(page.locator('.cs-otp')).toHaveText(/^\d{6}$/);
  return page.locator('.cs-otp').innerText();
}

test('withdrawal queue: accept, complete with the code, and reject', async ({ page }) => {
  test.slow();
  const customer = await richCustomer();
  const staff = await signInStaff();
  await useSessions(page, { customer, staff });
  const otp = await askToRedeem(page, '0.2');

  await page.goto('/admin/withdrawals');
  const mine = page.locator('section[data-withdrawal]').filter({ hasText: customer.phone });
  await expect(mine).toHaveCount(1);
  await expect(mine.locator('.status')).toHaveText('Requested');
  await expect(mine).toContainText('0.200 g');
  await checkScreen(page, 'withdrawals');

  await mine.getByRole('button', { name: 'Accept' }).click();
  await expect(mine.locator('.status')).toHaveText('Accepted');
  await page.reload();
  await expect(mine.locator('.status')).toHaveText('Accepted');
  await mine.getByLabel('Code from the customer').fill(wrong(otp));
  await mine.getByRole('button', { name: 'Complete and debit' }).click();
  await expect(page.getByRole('alert')).toHaveText('That code is wrong or has expired.');
  await checkScreen(page, 'withdrawals: wrong code');

  await mine.getByLabel('Code from the customer').fill(otp);
  await mine.getByLabel('Note').fill('One coin');
  await mine.getByRole('button', { name: 'Complete and debit' }).click();
  const receipt = page.locator('.receipt');
  await expect(receipt).toContainText('Withdrawal completed');
  // 1.348 g bought less the 0.200 g redeemed.
  await expect(receipt).toContainText('1.148 g');
  await expect(mine).toHaveCount(0);
  await checkScreen(page, 'withdrawals: completed');
  await receipt.getByRole('button', { name: 'Close' }).click();
  await expect(receipt).toHaveCount(0);

  await askToRedeem(page, '0.1');
  await page.goto('/admin/withdrawals');
  await mine.getByRole('button', { name: 'Reject' }).click();
  await mine.getByLabel('Reason').fill('Came without a phone');
  await checkScreen(page, 'withdrawals: reject');
  await mine.getByRole('button', { name: 'Yes, reject' }).click();
  await expect(mine).toHaveCount(0);
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Withdrawal queue' })).toBeVisible();
  await expect(mine).toHaveCount(0);
  const { withdrawals } = await call('GET', '/v1/withdrawals', { token: customer.tokens.access_token });
  expect(withdrawals.map((w) => w.status).sort()).toEqual(['completed', 'rejected']);
});

test('withdrawal queue: a held request says so and cannot be taken', async ({ page }) => {
  const customer = await richCustomer();
  const staff = await signInStaff();
  await useSessions(page, { customer, staff });
  // Nearly everything bought today, which the fraud check holds: the customer is told, and gets no code.
  await page.goto('/withdraw');
  await page.getByLabel('Quantity in grams').fill('1.3');
  await page.getByRole('button', { name: 'Get code' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'The shop is reviewing this request' })).toBeVisible();
  await expect(page.locator('.cs-otp')).toHaveCount(0);
  await checkScreen(page, 'withdraw: under review');
  await page.reload();
  await expect(page.locator('.cs-held li')).toContainText('1.300 g');
  await page.goto('/admin/withdrawals');
  const mine = page.locator('section[data-withdrawal]').filter({ hasText: customer.phone });
  await expect(mine.locator('.hold')).toHaveText('On hold for fraud review');
  await expect(mine.getByRole('button', { name: 'Accept' })).toHaveCount(0);
  await checkScreen(page, 'withdrawals: on hold');
  await mine.getByRole('button', { name: 'Reject' }).click();
  await mine.getByRole('button', { name: 'Yes, reject' }).click();
  await expect(mine).toHaveCount(0);
});

test('withdrawal queue: a server error is shown, and reading again recovers', async ({ ownerPage: page }) => {
  await page.route('**/v1/admin/withdrawals', (route) => route.fulfill({ status: 500, json: { error: { code: 'internal' } } }));
  await page.goto('/admin/withdrawals');
  await expect(page.getByRole('alert')).toHaveText('Something went wrong. Please try again.');
  await checkScreen(page, 'withdrawals: server error');
  await page.unroute('**/v1/admin/withdrawals');
  await page.getByRole('button', { name: 'Refresh' }).click();
  await expect(page.getByRole('alert')).toHaveCount(0);
});
