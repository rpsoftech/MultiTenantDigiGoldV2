// The platform (super admin) screens against the real api. Every account and tenant here is new, so reruns never
// collide, and the test shop itself is left alone.
import { randomUUID } from 'node:crypto';
import { checkScreen } from '../../lib/a11y.mjs';
import { call, clearRateLimits } from '../../lib/api.mjs';
import { compose, SHOP_NAME } from '../../lib/compose.mjs';
import { expect, test } from '../../lib/fixtures.mjs';
import { ownerToken, sql } from '../../lib/owner.mjs';
import { newEmail, totp } from '../../lib/shop-staff.mjs';

// Test value for accounts in a database that exists only while the tests run.
const PASSWORD = 'browser-test-platform-password';

/** A platform account, made the way the first one is made on a server. */
function createAdmin(role) {
  const email = newEmail();
  compose(['run', '--rm', '-T', 'api', 'create-superadmin', '--email', email, '--role', role], {
    input: `${PASSWORD}\n`,
    stdio: ['pipe', 'ignore', 'inherit'],
  });
  return email;
}

async function password(page, email) {
  clearRateLimits();
  await page.getByLabel('Email').fill(email);
  await page.getByLabel('Password').fill(PASSWORD);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

/** A first sign in from the sign in screen: it sets the second step up. */
async function firstSignIn(page, email) {
  await password(page, email);
  await expect(page.getByRole('heading', { name: /Set up/i })).toBeVisible();
  const secret = await page.locator('code[data-value]').innerText();
  await page.getByLabel('Six digit code').fill(totp(secret));
  await page.getByRole('button', { name: 'Sign in' }).click();
  const recovery = page.locator('li code');
  await expect(recovery.first()).toBeVisible();
  const codes = await recovery.allInnerTexts();
  await page.locator('button.done').click();
  await expect(page.getByRole('heading', { name: 'Tenants' })).toBeVisible();
  return { secret, codes };
}

const nav = (page, name) => page.getByRole('navigation').getByRole('link', { name }).click();

test('platform, god: onboard a tenant, look after it, act as its owner', async ({ page }) => {
  test.slow();
  const email = createAdmin('god');
  await page.goto('/platform');
  await expect(page).toHaveURL(/\/platform\/login$/);
  await checkScreen(page, 'platform: sign in');
  const { secret } = await firstSignIn(page, email);
  await expect(page.getByRole('link', { name: SHOP_NAME, exact: true })).toBeVisible();
  await checkScreen(page, 'platform: tenants');

  // Onboard.
  const id = randomUUID().slice(0, 8);
  const tenant = { name: `Shop ${id}`, domain: `p-${id}.localhost`, owner: newEmail() };
  const submit = page.getByRole('button', { name: 'Onboard' });
  await submit.click();
  await expect(page.getByRole('alert')).toBeVisible();
  await page.getByLabel('Shop name').fill(tenant.name);
  await page.getByLabel('Domain').fill(tenant.domain);
  await page.getByLabel('Owner email').fill(tenant.owner);
  await page.getByLabel('Owner first password').fill(PASSWORD);
  await submit.click();
  await expect(page.getByRole('status')).toContainText('Saved.');
  await page.getByRole('link', { name: tenant.name }).click();
  await expect(page.getByRole('heading', { name: tenant.name })).toBeVisible();
  await checkScreen(page, 'platform: tenant');

  // Status and plan, kept by the server.
  const state = page.locator('p.state');
  await page.locator('#tn-plan').selectOption('per_transaction');
  await page.getByRole('button', { name: 'Set plan' }).click();
  await expect(state).toContainText('Per transaction');
  await page.locator('#tn-status').selectOption('suspended');
  await page.getByRole('button', { name: 'Set status' }).click();
  await expect(state).toContainText('Suspended');
  await page.locator('#tn-status').selectOption('active');
  await page.getByRole('button', { name: 'Set status' }).click();
  await expect(state).toContainText('Active');

  // Act as the owner: a fresh code, a reason, a token that works on the shop's own domain until it is ended.
  const start = page.getByRole('button', { name: 'Start impersonation' });
  await page.getByLabel('Reason').fill('price setup');
  await start.click();
  await expect(page.getByRole('alert')).toHaveText('Enter your authenticator code again, then retry.');
  // The code of the next step: the one that signed in is spent.
  await page.getByLabel('Six digit code').fill(totp(secret, 1));
  await page.getByRole('button', { name: 'Verify code' }).click();
  await expect(page.getByText('Verified until')).toBeVisible();
  await start.click();
  const token = (await page.getByText(/^dgi_/).innerText()).trim();
  await checkScreen(page, 'platform: impersonating');
  const asOwner = () => call('GET', '/v1/admin/staff', { token, host: tenant.domain });
  expect(JSON.stringify(await asOwner())).toContain(tenant.owner);
  await page.getByRole('button', { name: 'End impersonation' }).click();
  await expect(start).toBeVisible();
  await expect(asOwner()).rejects.toThrow('HTTP 401');

  // Name and domains, with the code entered above. A new domain is listed as not verified and can be removed again.
  const renamed = `${tenant.name} Jewellers`;
  await page.getByLabel('Shop name').fill(renamed);
  await page.getByRole('button', { name: 'Change name' }).click();
  await expect(page.getByRole('heading', { name: renamed })).toBeVisible();
  expect((await call('GET', '/v1/tenant', { host: tenant.domain })).name).toBe(renamed);
  const added = `d-${id}.localhost`;
  await page.getByLabel('New domain').fill(added);
  await page.getByRole('button', { name: 'Add domain' }).click();
  const domain = page.locator(`li[data-domain="${added}"]`);
  await expect(domain).toContainText('Not verified');
  await expect(call('GET', '/v1/tenant', { host: added })).rejects.toThrow('HTTP 404');
  await checkScreen(page, 'platform: domains');
  await domain.getByRole('button', { name: 'Remove' }).click();
  await domain.getByRole('button', { name: 'Yes, remove it' }).click();
  await expect(domain).toHaveCount(0);

  // KYC terms: published for every shop after a second question, and never a second time. The code entered above
  // still counts.
  await nav(page, 'KYC terms');
  const version = `e2e-${id}`;
  const publish = page.getByRole('button', { name: 'Publish terms' });
  const yes = page.getByRole('button', { name: 'Yes, publish' });
  await page.getByLabel('Version').fill(version);
  await page.getByLabel('Link to the terms').fill('https://example.test/terms');
  await publish.click();
  await expect(page.getByText('This cannot be undone.')).toBeVisible();
  await checkScreen(page, 'platform: terms');
  await yes.click();
  await expect(page.getByRole('row').filter({ hasText: version })).toContainText('Current');
  await page.getByLabel('Version').fill(version);
  await page.getByLabel('Link to the terms').fill('https://example.test/terms');
  await publish.click();
  await yes.click();
  await expect(page.getByRole('alert')).toContainText('already published');
  await nav(page, 'Tenants');
  await page.getByRole('link', { name: renamed }).click();

  // Appearance: the live page config is saved as a new version and an older one restored.
  await page.getByRole('link', { name: 'Appearance' }).click();
  const versions = page.locator('section[data-version]');
  await expect(page.getByRole('button', { name: 'Save as live' })).toBeVisible();
  // A new tenant shows the built in pages: nothing is saved yet.
  await expect(versions).toHaveCount(0);
  const save = page.getByRole('button', { name: 'Save as live' });
  await save.click();
  await expect(page.getByRole('status')).toContainText('Saved.');
  await expect(versions).toHaveCount(1);
  await save.click();
  await expect(versions).toHaveCount(2);
  await versions.locator('button.restore').click();
  await expect(versions).toHaveCount(3);
  await checkScreen(page, 'platform: appearance');
  await page.getByRole('link', { name: 'Back to the tenant' }).click();

  // Provider settings are write only.
  await page.getByRole('link', { name: 'Vendor and provider settings' }).click();
  await page.locator('#pv-kind').selectOption('vendor');
  await page.locator('#pv-key_id').fill('vendor-test-key-9f3a');
  await page.locator('#pv-secret').fill('vendor-test-secret-0000000001');
  await page.locator('form button[type="submit"]').click();
  const vendor = page.locator('tr[data-row="vendor"]');
  await expect(vendor).toContainText('9f3a');
  await expect(page.locator('#pv-secret')).toHaveValue('');
  await checkScreen(page, 'platform: providers');
  await vendor.locator('button.revoke').click();
  await expect(vendor.locator('button.revoke')).toHaveCount(0);

  // Accounts.
  await nav(page, 'Accounts');
  const other = newEmail();
  await page.getByLabel('Email').fill(other);
  await page.getByLabel('Password').fill(PASSWORD);
  await page.getByRole('button', { name: 'Create account' }).click();
  // The list is paged and earlier runs' accounts come first.
  const more = page.locator('button.more');
  const row = page.getByRole('row').filter({ hasText: other });
  while (!(await row.count()) && (await more.count())) await more.click();
  await expect(row).toContainText('Two factor not set up');
  await row.locator('button.toggle').click();
  await expect(row.locator('button.toggle')).toHaveText('Activate');
  await checkScreen(page, 'platform: accounts');

  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page).toHaveURL(/\/platform\/login$/);
  await page.goto('/platform');
  await expect(page).toHaveURL(/\/platform\/login$/);
});

test('platform, support: answers a shop, and is refused what only a god user may', async ({ page }) => {
  const email = createAdmin('support');
  await page.goto('/platform/login');
  const { codes } = await firstSignIn(page, email);

  // Signing in again, with a recovery code.
  await page.getByRole('button', { name: 'Sign out' }).click();
  await password(page, email);
  await page.getByRole('button', { name: /recovery code/i }).click();
  await page.getByLabel(/recovery code/i).fill(codes[0]);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Tenants' })).toBeVisible();

  await nav(page, 'Accounts');
  await expect(page.getByRole('alert')).toHaveText('Your account is not allowed to do this.');
  await nav(page, 'Tenants');
  await page.getByRole('link', { name: SHOP_NAME, exact: true }).click();
  await expect(page.getByRole('heading', { name: SHOP_NAME })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Act as the owner' })).toHaveCount(0);

  // A shop may open only a few tickets an hour: earlier runs' are made older.
  sql(`UPDATE support_tickets SET created_at = created_at - interval '2 hours' WHERE tenant_id = :shop`);
  const owner = await ownerToken();
  const subject = `Rate question ${randomUUID().slice(0, 8)}`;
  const ticket = await call('POST', '/v1/support/tickets', { token: owner, key: `e2e-${randomUUID()}`, body: { subject, body: 'Please look.' } });
  await nav(page, 'Support tickets');
  await page.getByRole('button', { name: subject }).click();
  const thread = page.locator('section.thread');
  await expect(thread).toContainText('Please look.');
  await thread.getByLabel('Reply').fill('We are looking.');
  await thread.getByRole('button', { name: 'Send reply' }).click();
  await expect(thread).toContainText('We are looking.');
  await thread.locator('button[data-move="resolved"]').click();
  await expect(thread.locator('button[data-move="resolved"]')).toHaveCount(0);
  await checkScreen(page, 'platform: ticket');
  const seen = await call('GET', `/v1/support/tickets/${ticket.uuid}`, { token: owner });
  expect(seen.status).toBe('resolved');
  expect(seen.messages.map((m) => m.body)).toContain('We are looking.');
});

// The platform screens open on the platform's own address: a shop panel takes a token from there only.
const PLATFORM_URL = 'http://localhost';

test('platform, god: open a shop panel, change a setting, find it in the audit list and end', async ({ page }) => {
  test.slow();
  const email = createAdmin('god');
  await page.goto(`${PLATFORM_URL}/platform`);
  const { secret } = await firstSignIn(page, email);

  // A shop of this test's own, whose settings it may change.
  const id = randomUUID().slice(0, 8);
  const tenant = { name: `Panel ${id}`, domain: `a-${id}.localhost`, owner: newEmail() };
  await page.getByLabel('Shop name').fill(tenant.name);
  await page.getByLabel('Domain').fill(tenant.domain);
  await page.getByLabel('Owner email').fill(tenant.owner);
  await page.getByLabel('Owner first password').fill(PASSWORD);
  await page.getByRole('button', { name: 'Onboard' }).click();
  await expect(page.getByRole('status')).toContainText('Saved.');
  await page.getByRole('link', { name: tenant.name }).click();

  // The code of the next step: the one that signed in is spent.
  await page.getByLabel('Six digit code').fill(totp(secret, 1));
  await page.getByRole('button', { name: 'Verify code' }).click();
  await expect(page.getByText('Verified until')).toBeVisible();
  const reason = `set up invoices ${id}`;
  await page.getByLabel('Reason').fill(reason);
  await page.getByRole('button', { name: 'Start impersonation' }).click();

  // Every address either window asks for, to show the token is in none of them.
  const addresses = [];
  page.context().on('request', (request) => addresses.push(request.url()));
  const opened = page.waitForEvent('popup');
  await page.getByRole('button', { name: 'Open shop panel' }).click();
  const panel = await opened;
  const errors = [];
  panel.on('pageerror', (error) => errors.push(error.message));
  await expect(panel).toHaveURL(`http://${tenant.domain}/admin/dashboard`);
  const banner = panel.getByRole('complementary', { name: 'Acting as a shop' });
  await expect(banner).toContainText(tenant.name);
  await expect(banner).toContainText('Time left');
  const kept = () => panel.evaluate(() => JSON.stringify({ ...sessionStorage }) + JSON.stringify({ ...localStorage }) + document.cookie);
  expect(await kept()).not.toContain('dgi_');
  await checkScreen(panel, 'shop panel: dashboard');

  // Change a setting of the shop.
  await nav(panel, 'Invoice details');
  const values = {
    'Legal name of the business': `Panel ${id} Jewellers`,
    GSTIN: '24ABCDE1234F1Z5',
    'State code (first two digits of the GSTIN)': '24',
    Address: '1 Test Road, Rajkot',
    'Invoice prefix (1 to 3 capital letters or digits)': 'PN',
  };
  for (const [label, value] of Object.entries(values)) await panel.getByLabel(label, { exact: true }).fill(value);
  await panel.getByRole('button', { name: 'Save' }).click();
  await expect(panel.getByRole('status')).toHaveText('Saved.');

  // What only the shop may do is refused, and the screen says so.
  await nav(panel, 'API keys');
  await panel.getByLabel('Name of the system').fill(`e2e ${id}`);
  await panel.getByLabel('Read webhook addresses and deliveries').check();
  await panel.getByRole('button', { name: 'Make key' }).click();
  await expect(panel.getByRole('alert')).toHaveText('This is not allowed while acting as the shop. The shop has to do it.');
  await checkScreen(panel, 'shop panel: refused');

  await banner.getByRole('button', { name: 'End access' }).click();
  await expect(panel.getByRole('heading', { name: 'Access ended' })).toBeVisible();
  await expect(panel.getByRole('navigation')).toHaveCount(0);
  await checkScreen(panel, 'shop panel: ended');
  expect(addresses.filter((url) => url.includes('dgi_'))).toEqual([]);
  expect(await kept()).not.toContain('dgi_');

  // A reload keeps nothing.
  await panel.goto(`http://${tenant.domain}/admin/acting`);
  await expect(panel.getByRole('status')).toContainText('Open the shop panel from the platform screens.');
  expect(errors, 'script errors in the shop panel').toEqual([]);
  await panel.close();

  // The audit list names the platform user and the reason.
  await nav(page, 'Audit');
  const rows = page.locator('.trail li').filter({ hasText: tenant.name });
  const started = rows.filter({ hasText: 'Started acting as the shop' });
  // Each request made while acting is a row too, so the start can be a page down.
  const older = page.locator('button.more');
  await expect(rows.first()).toBeVisible();
  while (!(await started.count()) && (await older.count())) {
    const before = await page.locator('.trail li').count();
    await older.click();
    await expect.poll(() => page.locator('.trail li').count()).toBeGreaterThan(before);
  }
  await expect(started).toContainText(email);
  await expect(started).toContainText(reason);
  // More than one row: this route checks the sign in twice, and each check records the request.
  await expect(rows.filter({ hasText: 'PUT /v1/admin/invoice-settings' }).first()).toContainText(email);
  await expect(rows.filter({ hasText: 'Stopped acting as the shop' })).toContainText(email);
  await checkScreen(page, 'platform: audit');

  // Another account's password is reset: it has to choose a new one before anything else.
  const other = createAdmin('god');
  await nav(page, 'Accounts');
  // The list is paged and earlier runs' accounts come first.
  const more = page.locator('button.more');
  const row = page.getByRole('row').filter({ hasText: other });
  await expect(page.getByRole('row').first()).toBeVisible();
  while (!(await row.count()) && (await more.count())) {
    const before = await page.getByRole('row').count();
    await more.click();
    await expect.poll(() => page.getByRole('row').count()).toBeGreaterThan(before);
  }
  await row.getByRole('button', { name: 'Reset password' }).click();
  await row.getByRole('button', { name: 'Yes, reset it' }).click();
  const temporary = (await page.locator('app-shown-once code').innerText()).trim();
  await checkScreen(page, 'platform: password reset');
  await page.getByRole('button', { name: 'Sign out' }).click();

  clearRateLimits();
  await page.getByLabel('Email').fill(other);
  await page.getByLabel('Password').fill(temporary);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: /Set up/i })).toBeVisible();
  const second = await page.locator('code[data-value]').innerText();
  await page.getByLabel('Six digit code').fill(totp(second));
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.locator('button.done').click();
  await expect(page).toHaveURL(/\/platform\/password$/);
  await expect(page.getByRole('alert')).toContainText('Your password was reset.');
  await checkScreen(page, 'platform: forced password change');

  const next = `${PASSWORD}-next`;
  await page.getByLabel('Six digit code').fill(totp(second, 1));
  await page.getByRole('button', { name: 'Verify code' }).click();
  await expect(page.getByText('Verified until')).toBeVisible();
  await page.getByLabel('Current password').fill(temporary);
  await page.getByLabel('New password (at least 10 characters)').fill(next);
  await page.getByLabel('New password again').fill(next);
  await page.getByRole('button', { name: 'Change password' }).click();
  await expect(page.getByText('Password changed.')).toBeVisible();
  await nav(page, 'Tenants');
  await expect(page.getByRole('link', { name: SHOP_NAME, exact: true })).toBeVisible();
});
