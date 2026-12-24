import { randomUUID } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { checkScreen } from '../../lib/a11y.mjs';
import { call, clearRateLimits, creditAtCounter, signInCustomer } from '../../lib/api.mjs';
import { OWNER_EMAIL, OWNER_PASSWORD, SHOP_HOST } from '../../lib/compose.mjs';
import { sql } from '../../lib/owner.mjs';
import { addStaff, enrollSecondStep, istDate, newEmail, STAFF_PASSWORD, totp } from '../../lib/shop-staff.mjs';
import { expect, signInStaff, test, useStaffSession } from '../../lib/staff.mjs';

const SCREENS = ['dashboard', 'sips', 'transactions', 'staff', 'exports', 'password'];

const alert = (page) => page.getByRole('alert');
const nav = (page) => page.getByRole('navigation');
const fail500 = (route) => route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'internal error' } } });

async function fillSignIn(page, email, password) {
  await page.getByLabel('Email').fill(email);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

test('a signed out visitor is sent to the staff sign in', async ({ page }) => {
  for (const screen of SCREENS) {
    await page.goto(`/admin/${screen}`);
    await expect(page).toHaveURL(new RegExp(`/admin/login\\?return=%2Fadmin%2F${screen}$`));
    await expect(page.getByRole('heading', { name: 'Staff sign in' })).toBeVisible();
  }
});

test('staff sign in, wrong password, return path and sign out', async ({ page }) => {
  clearRateLimits();
  await page.goto('/admin/login?return=/admin/transactions');
  await checkScreen(page, 'staff sign in');

  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(alert(page)).toHaveText('Fill in every field that is not optional.');
  await checkScreen(page, 'staff sign in: empty');

  await fillSignIn(page, OWNER_EMAIL, 'not-the-password');
  await expect(alert(page)).toHaveText('Wrong email or password.');
  await checkScreen(page, 'staff sign in: wrong password');

  await page.getByLabel('Password').fill(OWNER_PASSWORD);
  await page.getByLabel('Password').press('Enter');
  await expect(page).toHaveURL(/\/admin\/transactions$/);
  await expect(page.getByRole('heading', { name: 'Transactions' })).toBeVisible();

  await nav(page).getByRole('button', { name: 'Sign out' }).click();
  await expect(page).toHaveURL(/\/admin\/login$/);
  await page.goto('/admin/dashboard');
  await expect(page).toHaveURL(/\/admin\/login\?return=%2Fadmin%2Fdashboard$/);

  // A return address outside the admin screens is not followed.
  await page.goto('/admin/login?return=https://example.test/');
  await fillSignIn(page, OWNER_EMAIL, OWNER_PASSWORD);
  await expect(page).toHaveURL(/shop\.localhost\/admin\/pricing$/);
});

test('staff sign in with an authenticator code', async ({ page }) => {
  const member = await addStaff('accountant');
  const secret = await enrollSecondStep(member);
  clearRateLimits();
  await page.goto('/admin/login?return=/admin/dashboard');
  await fillSignIn(page, member.email, member.password);
  await expect(page.getByLabel('Six digit code')).toBeVisible();
  await checkScreen(page, 'staff sign in: code');

  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(alert(page)).toHaveText('Fill in every field that is not optional.');

  // The code used to turn the second step on cannot be used again, so this is the next one.
  const code = totp(secret, 1);
  await page.getByLabel('Six digit code').fill(code === '000000' ? '111111' : '000000');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(alert(page)).toHaveText('That code is wrong or has expired.');
  await checkScreen(page, 'staff sign in: wrong code');

  await page.getByLabel('Six digit code').fill(code);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page).toHaveURL(/\/admin\/dashboard$/);
});

test('dashboard shows the money that moved, and refreshes', async ({ ownerPage: page }) => {
  const customer = await signInCustomer();
  await creditAtCounter(customer, 100_000);
  await page.goto('/admin/dashboard');
  const today = page.locator('section[data-period="today"]');
  const bought = today.getByRole('row', { name: /Counter buy\s+Gold/ });
  await expect(bought).toBeVisible();
  for (const name of ['Today', 'This week', 'This month', 'This year']) {
    await expect(page.getByRole('heading', { name, exact: true })).toBeVisible();
  }
  await checkScreen(page, 'dashboard');

  const before = Number(await today.locator('dd.count').textContent());
  expect(before).toBeGreaterThan(0);
  await creditAtCounter(customer, 100_000);
  await page.getByRole('button', { name: 'Refresh' }).click();
  await expect.poll(async () => Number(await today.locator('dd.count').textContent())).toBeGreaterThan(before);

  await page.route('**/v1/admin/metrics', fail500);
  await page.getByRole('button', { name: 'Refresh' }).click();
  await expect(alert(page)).toHaveText('Something went wrong. Please try again.');
  await checkScreen(page, 'dashboard: server error');
});

test('dashboard refuses counter staff in plain words', async ({ page }) => {
  const member = await addStaff('counter_staff');
  await useStaffSession(page, await signInStaff(member.email, member.password));
  await page.goto('/admin/dashboard');
  await expect(alert(page)).toHaveText('Only the shop owner can do this.');
});

test('sips lists plans, filters them and pages through them', async ({ ownerPage: page }) => {
  const customer = await signInCustomer();
  const token = customer.tokens.access_token;
  // The last minute of the day: the scheduler plans a debit 24 hours ahead, so tomorrow's stays "Coming up" whenever
  // this runs. With an earlier time it turns into a planned debit as soon as the scheduler ticks.
  const body = { metal: 'gold', frequency: 'daily', run_time: '23:59' };
  const start = (amount_paise) =>
    call('POST', '/v1/sips', { token, key: `e2e-${randomUUID()}`, body: { ...body, amount_paise } });
  // More plans than one page holds. They are cancelled, so no debit ever runs for them.
  const old = await start(10_000);
  await call('POST', `/v1/sips/${old.uuid}/cancel`, { token });
  // Seeded with psql: the api allows one customer only a few plans, and a page holds 50.
  sql(`INSERT INTO sips (tenant_id, customer_id, metal, amount_paise, frequency, run_time, status, created_at, cancelled_at, cancel_reason)
     SELECT s.tenant_id, s.customer_id, s.metal, s.amount_paise, s.frequency, s.run_time, 'cancelled', s.created_at - interval '1 day',
            s.cancelled_at, s.cancel_reason
       FROM sips s, generate_series(1, 51) WHERE s.uuid = '${old.uuid}'
        AND (SELECT count(*) FROM sips x WHERE x.tenant_id = s.tenant_id) < 52`);
  const failing = await start(11_100);
  // Seeded with psql: only a failed debit of the scheduler raises this count.
  sql(`UPDATE sips SET failure_count = 2 WHERE uuid = '${failing.uuid}'`);
  const paused = await start(12_300);
  await call('POST', `/v1/sips/${paused.uuid}/pause`, { token });

  await page.goto('/admin/sips');
  const row = (p) => page.locator(`tr[data-sip="${p.uuid}"]`);
  await expect(row(paused)).toContainText(customer.phone);
  await expect(row(paused)).toContainText('Paused');
  await expect(row(paused)).toContainText('₹123');
  await expect(row(failing)).toContainText('Active');
  await expect(page.locator('section[data-day="today"]')).toContainText('Date');
  const tomorrow = page.locator('section[data-day="tomorrow"]');
  await expect(tomorrow).toContainText(istDate(-1));
  // Debits run Monday to Friday, so before a weekend there is nothing to come.
  if ([0, 6].includes(new Date(istDate(-1)).getUTCDay())) await expect(tomorrow.locator('dd')).toHaveText([istDate(-1), '0', '₹0.00']);
  else await expect(tomorrow).toContainText('Coming up');
  await checkScreen(page, 'sips');

  const rows = page.locator('tr[data-sip]');
  await expect(rows).toHaveCount(50);
  await page.getByRole('button', { name: 'Show more' }).click();
  await expect.poll(() => rows.count()).toBeGreaterThan(50);

  await page.getByLabel('State').selectOption('paused');
  await page.getByRole('button', { name: 'Show', exact: true }).click();
  await expect(row(failing)).toHaveCount(0);
  await expect(row(paused)).toBeVisible();

  await page.getByLabel('State').selectOption('');
  await page.getByLabel('Only plans with failed debits').check();
  await page.getByRole('button', { name: 'Show', exact: true }).click();
  await expect(row(paused)).toHaveCount(0);
  await expect(row(failing)).toBeVisible();

  // Seeded with psql: earlier runs left cancelled plans with failed debits, and the empty list needs there to be none.
  sql(`UPDATE sips SET failure_count = 0 WHERE status = 'cancelled'`);
  await page.getByLabel('State').selectOption('cancelled');
  await page.getByRole('button', { name: 'Show', exact: true }).click();
  await expect(page.getByText('No plans.')).toBeVisible();
  await checkScreen(page, 'sips: none');

  await page.route(/\/v1\/admin\/sips(\?|$)/, fail500);
  await page.getByRole('button', { name: 'Show', exact: true }).click();
  await expect(alert(page)).toHaveText('Something went wrong. Please try again.');
  await checkScreen(page, 'sips: server error');
  // Leave no active plan behind to be debited.
  for (const p of [failing, paused]) await call('POST', `/v1/sips/${p.uuid}/cancel`, { token });
});

test('transactions downloads a csv file and refuses bad ranges', async ({ ownerPage: page }) => {
  const customer = await signInCustomer();
  await creditAtCounter(customer, 100_000);
  await page.goto('/admin/transactions');
  const download = page.getByRole('button', { name: 'Download CSV' });
  await download.click();
  await expect(alert(page)).toHaveText('Choose a first and last day, at most 366 days apart.');
  await checkScreen(page, 'transactions: no dates');

  await page.getByLabel('First day').fill(istDate(0));
  await page.getByLabel('Last day').fill(istDate(2));
  await download.click();
  await expect(alert(page)).toHaveText('Choose a first and last day, at most 366 days apart.');

  await page.getByLabel('First day').fill(istDate(400));
  await page.getByLabel('Last day').fill(istDate(0));
  await download.click();
  await expect(alert(page)).toHaveText('Choose a first and last day, at most 366 days apart.');

  await page.getByLabel('First day').fill(istDate(1));
  const [file] = await Promise.all([page.waitForEvent('download'), download.click()]);
  expect(file.suggestedFilename()).toBe(`transactions-${istDate(1)}-to-${istDate(0)}.csv`);
  const csv = await readFile(await file.path(), 'utf8');
  expect(csv.split('\n')[0]).toContain('time_ist,transaction_uuid,type');
  expect(csv).toContain(customer.phone);
  await expect(alert(page)).toHaveCount(0);
  await checkScreen(page, 'transactions');

  await page.route('**/v1/admin/transactions/export?*', fail500);
  await download.click();
  await expect(alert(page)).toHaveText('Something went wrong. Please try again.');
});

test('staff accounts are added, changed and kept by the server', async ({ ownerPage: page }) => {
  const email = newEmail();
  await page.goto('/admin/staff');
  const add = page.locator('form.add');
  const submit = add.getByRole('button', { name: 'Add' });
  await submit.click();
  await expect(alert(page)).toHaveText('Fill in every field that is not optional.');

  await add.getByLabel('Email').fill('nobody');
  await add.getByLabel(/^Password/).fill(STAFF_PASSWORD);
  await submit.click();
  await expect(alert(page)).toHaveText('Enter a valid email address.');

  await add.getByLabel('Email').fill(email);
  await add.getByLabel(/^Password/).fill('short');
  await submit.click();
  await expect(alert(page)).toHaveText('The password needs at least 10 characters.');
  await checkScreen(page, 'staff: weak password');

  await add.getByLabel('Role').selectOption('accountant');
  await add.getByLabel(/^Password/).fill(STAFF_PASSWORD);
  await submit.click();
  await expect(page.getByRole('status')).toHaveText('Account added.');
  const member = page.locator('section[data-staff]').filter({ has: page.getByRole('heading', { name: email }) });
  await expect(member).toContainText('Accountant · Active · Two step sign in is not set up');
  await expect(add.getByLabel('Email')).toHaveValue('');
  await checkScreen(page, 'staff: added');

  await add.getByLabel('Email').fill(email);
  await add.getByLabel(/^Password/).fill(STAFF_PASSWORD);
  await submit.click();
  await expect(alert(page)).toHaveText('This email is already used.');

  const save = member.getByRole('button', { name: 'Save changes' });
  await save.click();
  await expect(alert(page)).toHaveText('Nothing was changed.');

  await member.getByLabel('Role').selectOption('counter_staff');
  await member.getByLabel(/^New password/).fill('a-changed-staff-password');
  await save.click();
  await expect(page.getByRole('status')).toHaveText('Saved. That account is signed out everywhere.');
  await expect(member.getByLabel(/^New password/)).toHaveValue('');
  await page.reload();
  await expect(member).toContainText('Counter staff · Active');
  await expect(member.getByLabel('Role')).toHaveValue('counter_staff');
  await signInStaff(email, 'a-changed-staff-password');

  await member.getByLabel('Active').uncheck();
  await save.click();
  await expect(member).toContainText('Not active');
  await page.reload();
  await expect(member.getByLabel('Active')).not.toBeChecked();
  await expect(signInStaff(email, 'a-changed-staff-password')).rejects.toThrow('401');

  const own = page.locator('section[data-staff]').filter({ has: page.getByRole('heading', { name: OWNER_EMAIL, exact: true }) });
  await own.getByLabel('Role').selectOption('accountant');
  await own.getByRole('button', { name: 'Save changes' }).click();
  await expect(alert(page)).toHaveText('You cannot change your own account here.');
});

test('a lost authenticator is removed from the staff screen', async ({ ownerPage: page }) => {
  const member = await addStaff('accountant');
  await enrollSecondStep(member);
  await page.goto('/admin/staff');
  const row = page.locator(`section[data-staff="${member.uuid}"]`);
  await expect(row).toContainText('Two step sign in is on');
  await row.getByRole('button', { name: 'Reset two step sign in' }).click();
  await checkScreen(page, 'staff: confirm reset');
  await row.getByRole('button', { name: 'Cancel' }).click();
  await row.getByRole('button', { name: 'Reset two step sign in' }).click();
  await row.getByRole('button', { name: 'Yes, reset it' }).click();
  await expect(page.getByRole('status')).toHaveText('Two step sign in was reset.');
  await page.reload();
  await expect(row).toContainText('Two step sign in is not set up');
  // Without the second step, the password alone signs in again.
  expect((await signInStaff(member.email, member.password)).access_token).toBeTruthy();
});

test('data exports says so when the server has no export store', async ({ ownerPage: page }) => {
  const { access_token } = await signInStaff();
  const off = await call('GET', '/v1/admin/exports', { token: access_token }).then(() => false, (e) => /HTTP 404/.test(e.message));
  test.skip(!off, `${SHOP_HOST} has an export store`);
  await page.goto('/admin/exports');
  await expect(alert(page)).toHaveText('Data exports are not set up on this server. Contact support.');
  await checkScreen(page, 'exports: not set up');
  await page.getByRole('button', { name: 'Ask for an export' }).click();
  await expect(alert(page)).toHaveText('Data exports are not set up on this server. Contact support.');
});

// The test stack has no export store, so here the answers are put in by the test, in the shapes of api/openapi.yaml.
test('data exports asks, waits and gets a download link', async ({ ownerPage: page }) => {
  const made = {
    uuid: randomUUID(), kind: 'on_demand', date: istDate(), status: 'pending',
    created_at: new Date().toISOString(), expires_at: new Date(Date.now() + 7 * 86400e3).toISOString(),
  };
  const keys = [];
  await page.route('**/v1/admin/exports', (route) => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { items: [] } });
    keys.push(route.request().headers()['idempotency-key']);
    return keys.length === 1 ? fail500(route) : route.fulfill({ status: 202, json: made });
  });
  await page.route(`**/v1/admin/exports/${made.uuid}`, (route) =>
    route.fulfill({ json: { ...made, status: 'completed', size_bytes: 1234 } }),
  );
  await page.route(`**/v1/admin/exports/${made.uuid}/link`, (route) =>
    route.fulfill({ json: { url: '/v1/exports/download?token=t', expires_at: made.expires_at } }),
  );
  await page.goto('/admin/exports');
  await expect(page.getByText('No exports yet.')).toBeVisible();
  await checkScreen(page, 'exports: none');

  const ask = page.getByRole('button', { name: 'Ask for an export' });
  await ask.click();
  await expect(alert(page)).toHaveText('Something went wrong. Please try again.');
  await ask.click();
  const row = page.locator(`section[data-export="${made.uuid}"]`);
  await expect(row).toContainText('Waiting');
  expect(keys[1], 'the retry uses the same key').toBe(keys[0]);
  await checkScreen(page, 'exports: waiting');

  await row.getByRole('button', { name: 'Check again' }).click();
  await expect(row).toContainText('Ready');
  await row.getByRole('button', { name: 'Get download link' }).click();
  await expect(row.getByRole('link', { name: /^Download zip/ })).toHaveAttribute('href', '/v1/exports/download?token=t');
  await checkScreen(page, 'exports: ready');
});
