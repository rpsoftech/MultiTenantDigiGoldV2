import { randomUUID } from 'node:crypto';
import { checkScreen } from '../../lib/a11y.mjs';
import { call, clearRateLimits, codeFrom, creditAtCounter, nameCustomer, newPhone, signInCustomer } from '../../lib/api.mjs';
import { sql } from '../../lib/owner.mjs';
import { backdatePurchase, ensureInvoiceDetails, publishTerms, richCustomer, useSessions } from '../../lib/screens.mjs';
import { expect, signInStaff, test } from '../../lib/staff.mjs';

test.beforeAll(() => publishTerms());

/** A page signed in as a customer nobody else uses. */
async function asNewCustomer(page) {
  const customer = await signInCustomer();
  await useSessions(page, { customer });
  return customer;
}

for (const [path, heading] of [
  ['/kyc', 'KYC'],
  ['/profile', 'Profile'],
  ['/invoices', 'Invoices and statements'],
  ['/support', 'Support'],
]) {
  test(`${path}: a signed out customer signs in and comes back`, async ({ page }) => {
    clearRateLimits();
    const phone = newPhone();
    await page.goto(path);
    await expect(page).toHaveURL(new RegExp(`/login\\?return=%2F${path.slice(1)}$`));
    await page.getByLabel('Mobile number').fill(phone);
    const { otp } = await codeFrom(phone, 'login', () => page.getByRole('button', { name: 'Send code' }).click());
    await page.getByLabel('Six digit code').fill(otp);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page).toHaveURL(new RegExp(`${path}$`));
    await expect(page.getByRole('heading', { level: 1, name: heading })).toBeVisible();
    await expect(page.getByRole('alert')).toHaveCount(0);
  });
}

test('kyc: verify a PAN, which is kept masked', async ({ page }) => {
  const customer = await asNewCustomer(page);
  await page.goto('/kyc');
  await expect(page.locator('.tier')).toHaveText('KYC is not done.');
  const pan = page.getByLabel('PAN', { exact: true });
  const verify = page.getByRole('button', { name: 'Verify' });
  await checkScreen(page, 'kyc');

  await pan.fill('12345');
  await verify.click();
  await expect(page.getByRole('alert')).toHaveText('Enter a valid PAN, for example ABCDE1234F.');
  await checkScreen(page, 'kyc: bad PAN');
  await pan.fill('abcde1234f');
  await verify.click();
  await expect(page.getByRole('alert')).toHaveText('Agree to the terms to continue.');

  await page.getByLabel('I agree to the terms').check();
  await verify.click();
  await expect(page.getByRole('alert')).toHaveText('Add your name in your profile first, as it is on your PAN, then verify.');
  await checkScreen(page, 'kyc: no name');
  await nameCustomer(customer);
  await pan.fill('abcde1234f');
  await verify.click();
  await expect(page.locator('.tier')).toHaveText('KYC is complete.');
  await expect(page.locator('.latest')).toContainText('Verified');
  await expect(page.locator('main')).toContainText('XXXXXX234F');
  await expect(page.locator('main')).not.toContainText('ABCDE1234F');
  await expect(pan).toHaveCount(0);
  await checkScreen(page, 'kyc: complete');
  await page.getByRole('button', { name: 'Check again' }).click();
  await expect(page.getByRole('alert')).toHaveCount(0);
  await page.reload();
  await expect(page.locator('.tier')).toHaveText('KYC is complete.');

  // The verified name stays. The address can still change.
  await page.goto('/profile');
  const name = page.getByLabel('First name');
  await expect(name).toHaveValue('Asha');
  await name.fill('Usha');
  await page.getByLabel('Address').fill('1 New Road, Pune');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('alert')).toHaveText(
    'Your name was checked with your PAN and cannot be changed. It has been put back. Save again to keep your other changes.',
  );
  await expect(name).toHaveValue('Asha');
  await checkScreen(page, 'profile: name locked');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('status')).toHaveText('Saved.');
});

test('kyc: verified meanwhile, and a shop without a KYC provider', async ({ page }) => {
  const customer = await asNewCustomer(page);
  await nameCustomer(customer);
  await page.goto('/kyc');
  await page.getByLabel('PAN', { exact: true }).fill('ABCDE1234F');
  await page.getByLabel('I agree to the terms').check();
  const token = customer.tokens.access_token;
  const { version } = await call('GET', '/v1/kyc/terms', { token });
  await call('POST', '/v1/kyc/verifications', { token, key: `e2e-${randomUUID()}`, body: { pan: 'ABCDE1234F', terms_version: version, consent: true } });
  await page.getByRole('button', { name: 'Verify' }).click();
  await expect(page.getByRole('alert')).toHaveText('Your KYC is already complete.');
  await expect(page.locator('.tier')).toHaveText('KYC is complete.');

  // With no KYC_PROVIDER the server has no KYC routes, and answers as it does for any unknown path.
  await page.route('**/v1/kyc', (route) => route.fulfill({ status: 404, json: { error: { code: 'http_error', message: 'Not Found' } } }));
  await page.reload();
  await expect(page.getByRole('alert')).toHaveText('KYC is not available at this shop yet.');
  await checkScreen(page, 'kyc: not available');
});

test('profile: a name is asked for before an invoice, and then saved', async ({ page }) => {
  await ensureInvoiceDetails();
  const customer = await signInCustomer();
  await creditAtCounter(customer, 100_000);
  const transaction = sql(`SELECT t.uuid FROM transactions t JOIN customers c ON c.id = t.customer_id
    WHERE c.uuid = '${customer.tokens.subject.uuid}'`);
  await useSessions(page, { customer });
  await page.goto('/invoices');
  await page.getByLabel('Purchase transaction id').fill(transaction);
  await page.locator('.issue-invoice button').click();
  await expect(page.getByRole('alert')).toHaveText('Add your name in your profile first, then get the invoice.');
  await checkScreen(page, 'invoices: no name');

  await page.goto('/profile');
  const name = page.getByLabel('First name');
  await expect(name).toHaveValue('');
  await checkScreen(page, 'profile: empty');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('alert')).toHaveText('Enter your first name.');
  await checkScreen(page, 'profile: no name');
  await name.fill('Asha');
  await page.getByLabel('Address').fill('12 Lake Road, Pune 411001');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('status')).toHaveText('Saved.');
  await page.reload();
  await expect(name).toHaveValue('Asha');
});

test('invoices: issue one, read it, download it, and a statement of last month', async ({ page }) => {
  await ensureInvoiceDetails();
  const customer = await richCustomer();
  const month = backdatePurchase(customer.transaction);
  await useSessions(page, { customer });
  await page.goto('/invoices');
  await expect(page.getByText('No invoices yet.')).toBeVisible();
  await expect(page.getByText('No statements yet.')).toBeVisible();
  await checkScreen(page, 'invoices: empty');

  const alert = page.getByRole('alert');
  const transaction = page.getByLabel('Purchase transaction id');
  const issue = page.locator('.issue-invoice button');
  await transaction.fill(randomUUID());
  await issue.click();
  await expect(alert).toHaveText('This was not found.');
  await transaction.fill('not an id');
  await issue.click();
  await expect(alert).toHaveText('Check the transaction id or month and try again.');
  await checkScreen(page, 'invoices: bad id');

  await transaction.fill(customer.transaction);
  await issue.click();
  const invoice = page.locator('section[data-invoice]');
  await expect(invoice).toHaveCount(1);
  await expect(invoice).toContainText('₹10,000.00');
  await expect(invoice).toContainText('1.348 g');
  await expect(alert).toHaveCount(0);
  await invoice.getByRole('button', { name: 'Details' }).click();
  await expect(invoice.locator('.cs-rows')).toContainText('24ABCDE1234F1Z5');
  await expect(invoice.locator('.cs-rows')).toContainText('₹9,708.74');
  await checkScreen(page, 'invoices: details');

  await invoice.getByRole('button', { name: 'Make PDF link' }).click();
  const [download] = await Promise.all([page.waitForEvent('download'), invoice.getByRole('link', { name: 'Download PDF' }).click()]);
  expect(download.suggestedFilename()).toMatch(/\.pdf$/);

  await page.getByLabel('Month').fill(new Date().toISOString().slice(0, 7));
  await page.getByRole('button', { name: 'Get statement' }).click();
  await expect(alert).toHaveText('A statement can be made once the month has ended.');
  await page.getByLabel('Month').fill(month);
  await page.getByRole('button', { name: 'Get statement' }).click();
  const statement = page.locator('section[data-statement]');
  await expect(statement).toHaveCount(1);
  await expect(statement).toContainText('0.000 g → 1.348 g');
  await statement.getByRole('button', { name: 'Show entries' }).click();
  await expect(statement.getByRole('listitem')).toContainText('Bought at the shop');
  await checkScreen(page, 'invoices: statement');
  await statement.getByRole('button', { name: 'Make PDF link' }).click();
  await expect(statement.getByRole('link', { name: 'Download PDF' })).toBeVisible();

  await page.reload();
  await expect(invoice).toHaveCount(1);
  await expect(statement).toHaveCount(1);
  // The entry's own button invoices that purchase, and pressing it again makes no other one.
  await statement.getByRole('button', { name: 'Show entries' }).click();
  await statement.getByRole('button', { name: 'Get invoice' }).click();
  await expect(invoice).toHaveCount(2);
  const again = page.waitForResponse((r) => r.url().endsWith('/v1/invoices') && r.request().method() === 'POST');
  await statement.getByRole('button', { name: 'Get invoice' }).click();
  await (await again).finished();
  await expect(page.locator('.issue-invoice button')).toBeEnabled();
  await expect(alert).toHaveCount(0);
  await expect(invoice).toHaveCount(2);
});

test('support: open a ticket, reply, resolve, reopen and close', async ({ page }) => {
  const customer = await asNewCustomer(page);
  await page.goto('/support');
  await expect(page.getByText('No tickets yet.')).toBeVisible();
  await checkScreen(page, 'support: empty');
  const alert = page.getByRole('alert');
  await page.getByRole('button', { name: 'Open ticket' }).click();
  await expect(alert).toBeVisible();
  await expect(alert).toHaveText('Fill in every field that is not optional.');

  await page.getByLabel('Subject').fill('Coin not ready');
  await page.getByLabel('Message').fill('I asked for a coin on Monday.');
  await page.getByRole('button', { name: 'Open ticket' }).click();
  const ticket = page.locator('article[data-ticket]');
  const state = ticket.locator('.state');
  const row = page.locator('li[data-row]');
  await expect(ticket.getByRole('heading', { name: 'Coin not ready' })).toBeVisible();
  await expect(row).toContainText('Open');
  await expect(page.getByLabel('Subject')).toHaveValue('');
  await checkScreen(page, 'support: ticket');

  const uuid = await ticket.getAttribute('data-ticket');
  const { access_token: owner } = await signInStaff();
  await call('POST', `/v1/support/tickets/${uuid}/replies`, { token: owner, key: `e2e-${randomUUID()}`, body: { body: 'It is ready now.' } });
  await page.reload();
  await row.getByRole('button', { name: 'Coin not ready' }).click();
  await expect(ticket.locator('.msg')).toHaveCount(2);
  await expect(ticket.locator('.msg').last()).toContainText('Shop');
  await expect(ticket.locator('.msg').last()).toContainText('It is ready now.');

  await page.getByLabel('Your reply').fill('Thank you.');
  await page.getByRole('button', { name: 'Send reply' }).click();
  await expect(ticket.locator('.msg')).toHaveCount(3);
  await expect(page.getByLabel('Your reply')).toHaveValue('');
  await ticket.getByRole('button', { name: 'Mark resolved' }).click();
  await expect(state).toHaveText('Resolved');
  await expect(row).toContainText('Resolved');
  await checkScreen(page, 'support: resolved');
  await ticket.getByRole('button', { name: 'Reopen' }).click();
  await expect(state).toHaveText('Open');
  await ticket.getByRole('button', { name: 'Close ticket' }).click();
  await expect(state).toHaveText('Closed');
  await expect(page.getByLabel('Your reply')).toHaveCount(0);
  await page.reload();
  await expect(row).toContainText('Closed');
  await row.getByRole('button', { name: 'Coin not ready' }).click();
  await expect(ticket.locator('.msg')).toHaveCount(3);
  await checkScreen(page, 'support: closed');

  // Closed by the shop or another tab while this one still shows a reply box.
  const second = await call('POST', '/v1/support/tickets', { token: customer.tokens.access_token, key: `e2e-${randomUUID()}`, body: { subject: 'Second', body: 'Hello' } });
  await page.reload();
  await row.getByRole('button', { name: 'Second' }).click();
  await call('POST', `/v1/support/tickets/${second.uuid}/status`, { token: owner, body: { status: 'closed' } });
  await page.getByLabel('Your reply').fill('Still there?');
  await page.getByRole('button', { name: 'Send reply' }).click();
  await expect(alert).toHaveText('This ticket is closed. Open a new one.');
  await checkScreen(page, 'support: closed meanwhile');
});
