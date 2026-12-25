// The owner's settings screens against the real api: load, change, reload, and one refused input or server error each.
import http from 'node:http';
import { randomUUID } from 'node:crypto';
import { checkScreen } from '../../lib/a11y.mjs';
import { call } from '../../lib/api.mjs';
import { RATE_PAISE_G, SHOP_HOST } from '../../lib/compose.mjs';
import { ownerToken, sql } from '../../lib/owner.mjs';
import { expect, test } from '../../lib/staff.mjs';

const INTERNAL = { status: 500, json: { error: { code: 'internal', message: 'internal error' } } };
const GENERIC = 'Something went wrong. Please try again.';

test.describe('pricing', () => {
  // The other tests count on the silver price the shop started with.
  test.afterEach(async () => {
    const token = await ownerToken();
    const { items } = await call('GET', '/v1/admin/pricing', { token });
    const base_updated_at = items.find((i) => i.metal === 'silver')?.updated_at ?? null;
    const body = {
      base_updated_at, mode: 'fixed', fixed_rate_paise_g: RATE_PAISE_G, margin_type: 'none', margin_value: 0,
      gst_enabled: true, gst_bps: 300, weekend_trading: false,
    };
    await call('PUT', '/v1/admin/pricing/silver', { token, body });
  });

  test('a saved price is kept, a refused one and a changed one are explained', async ({ ownerPage: page }) => {
    await page.goto('/admin/pricing');
    const silver = page.locator('section[data-metal="silver"]');
    const rate = silver.getByLabel('Rate per gram in rupees, before GST');
    const save = silver.getByRole('button', { name: 'Save' });
    await expect(rate).toHaveValue('7200');
    await checkScreen(page, 'pricing');

    await rate.fill('abc');
    await save.click();
    await expect(silver.getByRole('alert')).toHaveText('Enter a rate above zero, for example 6500.');
    await checkScreen(page, 'pricing: bad rate');

    await rate.fill('95.5');
    await silver.getByLabel('GST percent').fill('150');
    await save.click();
    await expect(silver.getByRole('alert')).toHaveText('These settings are not allowed. Check the values.');

    await silver.getByLabel('GST percent').fill('3');
    await save.click();
    await expect(silver.getByRole('status')).toHaveText('Saved.');
    await checkScreen(page, 'pricing: saved');
    await page.reload();
    await expect(rate).toHaveValue('95.5');

    await silver.getByLabel('Price type').selectOption('dynamic');
    await silver.getByLabel('Margin', { exact: true }).selectOption('percent');
    await silver.getByLabel('Margin percent').fill('2.5');
    await silver.getByLabel('Sell when the market is closed, at the last rate').check();
    await save.click();
    await expect(silver.getByRole('status')).toHaveText('Saved.');
    await checkScreen(page, 'pricing: market price');
    await page.reload();
    await expect(silver.getByLabel('Margin percent')).toHaveValue('2.5');
    await expect(silver.getByLabel('Sell when the market is closed, at the last rate')).toBeChecked();

    // Someone else saves in between: the screen says so and shows what is stored.
    const token = await ownerToken();
    const { items } = await call('GET', '/v1/admin/pricing', { token });
    const stored = items.find((i) => i.metal === 'silver');
    await call('PUT', '/v1/admin/pricing/silver', {
      token,
      body: {
        base_updated_at: stored.updated_at, mode: 'fixed', fixed_rate_paise_g: 8800, margin_type: 'none', margin_value: 0,
        gst_enabled: true, gst_bps: 300, weekend_trading: false,
      },
    });
    await save.click();
    await expect(silver.getByRole('alert')).toHaveText('Someone else changed these settings. The new values are shown.');
    await expect(rate).toHaveValue('88');
    await checkScreen(page, 'pricing: changed elsewhere');
  });
});

/** Drags the handle to the top of the target, with touch events or with the mouse. */
async function drag(page, handle, target, touch) {
  const from = await handle.boundingBox();
  const to = await target.boundingBox();
  const x = from.x + from.width / 2;
  const points = Array.from({ length: 8 }, (_, i) => from.y + from.height / 2 + ((to.y + 5 - from.y - from.height / 2) * (i + 1)) / 8);
  if (!touch) {
    await page.mouse.move(x, from.y + from.height / 2);
    await page.mouse.down();
    for (const y of points) await page.mouse.move(x, y);
    return page.mouse.up();
  }
  const session = await page.context().newCDPSession(page);
  const send = (type, touchPoints) => session.send('Input.dispatchTouchEvent', { type, touchPoints });
  await send('touchStart', [{ x, y: from.y + from.height / 2 }]);
  for (const y of points) await send('touchMove', [{ x, y }]);
  await send('touchEnd', []);
  await session.detach();
}

test.describe('page config', () => {
  let original;
  test.beforeEach(async () => {
    original = (await call('GET', '/v1/page-config')).config;
  });
  // The home page other tests see is the one from before.
  test.afterEach(async () => {
    const token = await ownerToken();
    const live = await call('GET', '/v1/page-config');
    await call('PUT', '/v1/admin/page-config', { token, body: { base_version: live.version, config: original } });
  });

  test('check, save, view and restore', async ({ ownerPage: page }) => {
    const box = page.getByLabel('Config JSON');
    /** The editor opens in the visual view. */
    const json = () => page.getByRole('button', { name: 'JSON', exact: true }).click();
    await page.goto('/admin/page-config');
    await json();
    await expect(box).toHaveValue(/"pages"/);
    await checkScreen(page, 'page config');
    const before = await box.inputValue();

    await box.fill('{');
    await page.getByRole('button', { name: 'Check' }).click();
    await expect(page.getByRole('alert')).toContainText('This is not valid JSON:');
    await checkScreen(page, 'page config: not json');

    await box.fill('{"pages": 1}');
    await page.getByRole('button', { name: 'Save and publish' }).click();
    await expect(page.getByRole('alert')).toContainText('Fix these before saving:');
    await checkScreen(page, 'page config: invalid');

    const changed = JSON.parse(before);
    const mark = `Test shop ${randomUUID().slice(0, 8)}`;
    changed.tenantName = mark;
    await box.fill(JSON.stringify(changed));
    await page.getByRole('button', { name: 'Save and publish' }).click();
    await expect(page.getByRole('status')).toHaveText('Saved. It is live now.');
    await checkScreen(page, 'page config: saved');
    await page.reload();
    await json();
    await expect(box).toHaveValue(new RegExp(mark));

    // A second version, so there is an older one to view and restore.
    await box.fill(before);
    await page.getByRole('button', { name: 'Save and publish' }).click();
    await expect(page.getByRole('status')).toHaveText('Saved. It is live now.');
    // Named by its number: the list is read again after the save, so a place in it can still move.
    const second = (await call('GET', '/v1/page-config')).version;
    await expect(page.locator(`section[data-version="${second}"]`)).toBeVisible();
    const older = page.locator(`section[data-version="${second - 1}"]`);
    await older.getByRole('button', { name: 'View' }).click();
    await expect(older.locator('pre')).toContainText(mark);
    await checkScreen(page, 'page config: a version');
    await older.getByRole('button', { name: 'Restore' }).click();
    await older.getByRole('button', { name: 'Restore and publish' }).click();
    await expect(page.getByRole('status')).toHaveText('Restored. It is live now.');
    await page.reload();
    await json();
    await expect(box).toHaveValue(new RegExp(mark));

    // Someone else saves in between.
    const live = await call('GET', '/v1/page-config');
    await call('PUT', '/v1/admin/page-config', {
      token: await ownerToken(), body: { base_version: live.version, config: live.config },
    });
    await page.getByRole('button', { name: 'Save and publish' }).click();
    await expect(page.getByRole('alert')).toContainText('Someone saved another version.');
    await checkScreen(page, 'page config: changed elsewhere');
  });

  test('reorder, save, reload, and a visitor sees it only after the save', async ({ ownerPage: page, hasTouch }) => {
    const order = (where) =>
      where.locator('app-page-renderer > div > *').evaluateAll((all) => all.map((el) => el.tagName.split('-')[1].toLowerCase()));
    const visitor = await page.context().newPage();
    const visit = async () => {
      await visitor.goto('/');
      await expect(visitor.locator('app-hero-section')).toBeVisible();
      return order(visitor);
    };
    const before = await visit();
    expect(before).toEqual(['header', 'hero', 'footer']);

    await page.goto('/admin/page-config');
    const cards = page.locator('app-page-config-editor li[data-type]');
    const listed = () => cards.evaluateAll((all) => all.map((el) => el.dataset.type));
    const card = (type) => page.locator(`app-page-config-editor li[data-type="${type}"]`);
    const preview = page.frameLocator('iframe[title="Preview of the unsaved page"]');
    await expect(preview.locator('app-hero-section')).toBeVisible();
    await checkScreen(page, 'page config: visual editor');

    // With the keyboard.
    await card('hero').getByRole('button', { name: 'Move up' }).focus();
    await page.keyboard.press('Enter');
    await expect(page.locator('app-page-config-editor .spoken')).toHaveText('Hero moved to position 1 of 3.');
    await expect(card('hero').getByRole('button', { name: 'Move down' })).toBeFocused();
    await expect.poll(() => order(preview)).toEqual(['hero', 'header', 'footer']);

    // By dragging: a finger at phone width, the mouse otherwise.
    await cards.nth(1).evaluate((el) => el.scrollIntoView({ block: 'center' }));
    await drag(page, card('footer').locator('.handle'), cards.nth(0), hasTouch);
    await expect.poll(listed).toEqual(['footer', 'hero', 'header']);

    // A field, and the preview shows it.
    await card('hero').getByRole('button', { name: 'Edit' }).click();
    await card('hero').getByLabel('Title', { exact: true }).fill('Words of our own');
    await expect(preview.getByRole('heading', { includeHidden: true, name: 'Words of our own' })).toBeVisible();
    await checkScreen(page, 'page config: a section open');

    // Nothing is public yet, and leaving asks first.
    expect(await visit()).toEqual(before);
    page.once('dialog', (dialog) => dialog.dismiss());
    await page.getByRole('link', { name: 'Pricing', exact: true }).click();
    await expect(page).toHaveURL(/\/admin\/page-config$/);
    expect(await listed()).toEqual(['footer', 'hero', 'header']);

    await page.getByRole('button', { name: 'Save and publish' }).click();
    await expect(page.getByRole('status')).toHaveText('Saved. It is live now.');
    expect(await visit()).toEqual(['footer', 'hero', 'header']);
    await expect(visitor.getByRole('heading', { name: 'Words of our own' })).toBeVisible();
    await page.reload();
    await expect.poll(listed).toEqual(['footer', 'hero', 'header']);
    await visitor.close();
  });

  test('upload a logo: it shows in the preview, and to a visitor only after the save', async ({ ownerPage: page }) => {
    const visitor = await page.context().newPage();
    const logo = visitor.locator('app-header-section img');
    const visit = async () => {
      await visitor.goto('/');
      await expect(visitor.locator('app-header-section .brand')).toBeVisible();
    };
    await visit();
    await expect(logo).toHaveCount(0);

    await page.goto('/admin/page-config');
    const header = page.locator('app-page-config-editor li[data-type="header"]');
    await header.getByRole('button', { name: 'Edit' }).click();
    const picker = header.getByLabel('Or upload a logo');
    const send = (buffer) => picker.setInputFiles({ name: 'logo.png', mimeType: 'image/png', buffer });

    await send(Buffer.from('<script>alert(1)</script>'));
    await expect(header.getByRole('alert')).toHaveText('This file is not a PNG, JPEG or WebP picture.');
    await expect(header.getByLabel('Logo link')).toHaveValue('');

    // Any real picture will do: a corner of the screen.
    await send(await page.screenshot({ clip: { x: 0, y: 0, width: 120, height: 40 } }));
    await expect(header.getByLabel('Logo link')).toHaveValue(/^\/v1\/media\/[0-9a-f-]{36}$/);
    const width = (where) => where.evaluate((img) => (img.complete ? img.naturalWidth : 0));
    const preview = page.frameLocator('iframe[title="Preview of the unsaved page"]');
    await expect.poll(() => width(preview.locator('app-header-section img'))).toBeGreaterThan(0);
    await checkScreen(page, 'page config: a picture uploaded');
    await visit();
    await expect(logo).toHaveCount(0);

    await page.getByRole('button', { name: 'Save and publish' }).click();
    await expect(page.getByRole('status')).toHaveText('Saved. It is live now.');
    await visit();
    await expect.poll(() => width(logo)).toBeGreaterThan(0);
    await visitor.close();
  });
});

test.describe('provider accounts', () => {
  // Only the ERP and mail slots are used: a payment account left active would change what the buy screen does.
  test.afterEach(async () => {
    const token = await ownerToken();
    for (const kind of ['erp', 'email']) {
      await call('DELETE', `/v1/admin/provider-configs/${kind}`, { token }).catch(() => {});
    }
  });

  test('save, replace and remove, without ever showing a secret again', async ({ ownerPage: page }) => {
    await page.goto('/admin/provider-configs');
    const erp = page.locator('section[data-kind="erp"]');
    const address = erp.getByLabel('Server address (https)');
    const key = erp.getByLabel('API key');
    await expect(erp.getByRole('heading', { name: 'ERP' })).toBeVisible();
    await checkScreen(page, 'providers');

    await erp.getByRole('button', { name: /^(Save|Replace)$/ }).click();
    await expect(erp.getByRole('alert')).toHaveText('Fill in every field that is not optional.');
    await checkScreen(page, 'providers: missing field');

    await address.fill('http://erp.example.test');
    await key.fill('erp-test-key-000000000001');
    await erp.getByRole('button', { name: /^(Save|Replace)$/ }).click();
    await expect(erp.getByRole('alert')).toHaveText(/not accepted/);
    await checkScreen(page, 'providers: refused');

    await address.fill('https://erp.example.test');
    await erp.getByRole('button', { name: /^(Save|Replace)$/ }).click();
    await expect(erp.getByRole('status')).toContainText('Saved.');
    await expect(key).toHaveValue('');
    await checkScreen(page, 'providers: saved');
    await page.reload();
    await expect(erp.locator('.state')).toContainText('****0001');
    await expect(address).toHaveValue('');

    await address.fill('https://erp.example.test');
    await key.fill('erp-test-key-000000000002');
    await erp.getByRole('button', { name: 'Replace' }).click();
    await expect(erp.locator('.state')).toContainText('****0002');

    await erp.getByRole('button', { name: 'Remove these details' }).click();
    await checkScreen(page, 'providers: confirm remove');
    await erp.getByRole('button', { name: 'Yes, remove them' }).click();
    await expect(erp.locator('.state')).toHaveText('Revoked. Nothing is stored.');
    await page.reload();
    await expect(erp.locator('.state')).toHaveText('Revoked. Nothing is stored.');
    await checkScreen(page, 'providers: removed');

    await page.route('**/v1/admin/provider-configs/email', (route) => route.fulfill(INTERNAL));
    const mail = page.locator('section[data-kind="email"]');
    await mail.getByLabel('Mail server').fill('smtp.example.test');
    await mail.getByLabel('Sender address').fill('shop@example.test');
    await mail.getByRole('button', { name: /^(Save|Replace)$/ }).click();
    await expect(mail.getByRole('alert')).toHaveText(GENERIC);
  });
});

test.describe('webhooks', () => {
  // An address left behind would be sent the events of later tests.
  test.afterEach(async () => {
    const token = await ownerToken();
    const { items } = await call('GET', '/v1/admin/webhooks', { token });
    for (const e of items) await call('DELETE', `/v1/admin/webhooks/${e.uuid}`, { token });
  });

  test('add, change, test, look at deliveries, rotate and remove', async ({ ownerPage: page }) => {
    test.slow();
    const url = `https://hooks.example.test/${randomUUID()}`;
    await page.goto('/admin/webhooks');
    await expect(page.getByRole('heading', { name: 'Add an address' })).toBeVisible();
    await checkScreen(page, 'webhooks');

    const address = page.getByLabel('Address (https)');
    await address.fill('http://hooks.example.test/x');
    await page.getByRole('button', { name: 'Add' }).click();
    await expect(page.getByRole('alert')).toContainText('This address was not accepted.');
    // The page accepts this one and the server refuses it.
    await address.fill('https://127.0.0.1/x');
    await page.getByRole('button', { name: 'Add' }).click();
    await expect(page.getByRole('alert')).toContainText('This address was not accepted.');
    await checkScreen(page, 'webhooks: refused');

    await address.fill(url);
    await page.getByLabel('Note for yourself').fill('Books');
    await page.getByLabel('Fraud flag raised').check();
    await page.getByRole('button', { name: 'Add' }).click();
    const secret = page.locator('.once code');
    await expect(secret).not.toBeEmpty();
    const first = await secret.textContent();
    await checkScreen(page, 'webhooks: secret shown');
    await page.getByRole('button', { name: 'I have saved it' }).click();
    await expect(secret).toHaveCount(0);

    await page.reload();
    const endpoint = page.locator('section[data-endpoint]').filter({ hasText: url });
    await expect(endpoint).toContainText('On');
    await expect(endpoint).toContainText('Books');
    await expect(endpoint.getByRole('listitem')).toHaveText(['Fraud flag raised']);
    await expect(page.locator('body')).not.toContainText(first);

    await endpoint.getByRole('button', { name: 'Change' }).click();
    // The form draws a moment later: unticking before that would do nothing.
    await expect(page.getByLabel('Fraud flag raised')).toBeChecked();
    await page.getByLabel('Note for yourself').fill('Ledger');
    await page.getByLabel('Fraud flag raised').uncheck();
    await page.getByRole('button', { name: 'Save changes' }).click();
    await expect(page.getByRole('status')).toHaveText('Saved.');
    await page.reload();
    await expect(endpoint).toContainText('Ledger');
    await expect(endpoint.getByRole('listitem')).toHaveText(['Every event']);

    await endpoint.getByRole('button', { name: 'Send test' }).click();
    await expect(page.getByRole('status')).toHaveText('Test queued. See the deliveries below.');
    await page.getByLabel('Address', { exact: true }).selectOption({ label: url });
    // Events of other tests may be sent here too, so the test delivery is picked out by name.
    const sent = page.locator('article[data-delivery]').filter({ has: page.getByRole('heading', { name: 'Test', exact: true }) });
    await expect(sent).toHaveCount(1);
    const uuid = await sent.getAttribute('data-delivery');
    const delivery = page.locator(`article[data-delivery="${uuid}"]`);
    await delivery.getByRole('button', { name: 'Tries' }).click();
    await expect(delivery.getByRole('listitem').first()).toBeVisible();
    await checkScreen(page, 'webhooks: delivery');

    // No address here can be reached, so a delivery only fails after hours of retries: it is marked failed by hand.
    sql(`UPDATE webhook_deliveries SET status = 'failed', last_error = 'retries_exhausted' WHERE uuid = '${uuid}'`);
    await page.getByLabel('State', { exact: true }).selectOption('failed');
    await expect(delivery).toContainText('Gave up after all tries');
    await checkScreen(page, 'webhooks: failed delivery');
    await page.getByLabel('State', { exact: true }).selectOption('');
    await delivery.getByRole('button', { name: 'Send again' }).click();
    await expect(delivery).not.toContainText('Gave up after all tries');
    await expect(page.getByRole('alert')).toHaveCount(0);

    await endpoint.getByRole('button', { name: 'Turn off' }).click();
    await expect(endpoint).toContainText('Off');
    await page.reload();
    await expect(endpoint).toContainText('Off');
    await endpoint.getByRole('button', { name: 'Turn on' }).click();
    await expect(endpoint).toContainText('On');

    await endpoint.getByRole('button', { name: 'New secret' }).click();
    await checkScreen(page, 'webhooks: confirm new secret');
    await endpoint.getByRole('button', { name: 'Yes, make a new secret' }).click();
    await expect(secret).not.toBeEmpty();
    expect(await secret.textContent()).not.toBe(first);
    await page.getByRole('button', { name: 'I have saved it' }).click();

    await endpoint.getByRole('button', { name: 'Remove' }).click();
    await endpoint.getByRole('button', { name: 'Yes, remove this address' }).click();
    await expect(endpoint).toHaveCount(0);
    await page.reload();
    await expect(page.getByRole('heading', { name: 'Add an address' })).toBeVisible();
    await expect(endpoint).toHaveCount(0);
  });
});

/** The status of the call a shop's own system makes with a key. */
function whoami(key) {
  return new Promise((resolve, reject) => {
    const headers = { Host: SHOP_HOST, Authorization: `Bearer ${key}` };
    http.get({ host: '127.0.0.1', port: 80, path: '/integration/v1/whoami', headers }, (res) => {
      res.resume();
      resolve(res.statusCode);
    }).on('error', reject);
  });
}

test('api keys: make one, use it, revoke it', async ({ ownerPage: page }) => {
  const name = `Books ${randomUUID().slice(0, 8)}`;
  await page.goto('/admin/api-keys');
  const create = page.getByRole('button', { name: 'Make key' });
  await create.click();
  await expect(page.getByRole('alert')).toHaveText(/name/i);
  await checkScreen(page, 'api keys: incomplete');

  await page.getByLabel('Name of the system').fill(name);
  await page.getByLabel('Read webhook addresses and deliveries').check();
  await create.click();
  const shown = page.locator('.once code');
  await expect(shown).toHaveText(/^dgk_/);
  const key = await shown.textContent();
  await checkScreen(page, 'api keys: key shown');
  expect(await whoami(key)).toBe(200);
  await page.getByRole('button', { name: 'I have saved it' }).click();

  await page.reload();
  const row = page.locator('section[data-key]').filter({ hasText: name });
  await expect(row).toContainText('Active');
  await expect(row).toContainText('Last used on');
  await expect(page.locator('body')).not.toContainText(key);
  await checkScreen(page, 'api keys');

  await row.getByRole('button', { name: 'Revoke' }).click();
  await checkScreen(page, 'api keys: confirm revoke');
  await row.getByRole('button', { name: 'Yes, revoke this key' }).click();
  await expect(row).toContainText('Revoked');
  await page.reload();
  await expect(row).toContainText('Revoked');
  await expect(row.getByRole('button')).toHaveCount(0);
  expect(await whoami(key)).toBe(401);

  await page.route('**/v1/admin/api-keys', (route) => (route.request().method() === 'POST' ? route.fulfill(INTERNAL) : route.continue()));
  await page.getByLabel('Name of the system').fill(name);
  await page.getByLabel('Read webhook addresses and deliveries').check();
  await create.click();
  await expect(page.getByRole('alert')).toHaveText(GENERIC);
  await checkScreen(page, 'api keys: server error');
});

test('invoice details: never set, refused, saved', async ({ ownerPage: page }) => {
  // Saved details cannot be removed through the api, and the first visit of a shop must work every time.
  sql('DELETE FROM invoice_profiles WHERE tenant_id = :shop');
  await page.goto('/admin/invoice-settings');
  await expect(page.getByText('Not set up yet.')).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
  await checkScreen(page, 'invoice details: not set');

  const save = page.getByRole('button', { name: 'Save' });
  await save.click();
  await expect(page.getByRole('alert')).toHaveText('These details were not accepted. Check every field.');
  await checkScreen(page, 'invoice details: refused');

  const values = {
    'Legal name of the business': 'Browser Test Jewellers',
    GSTIN: '24ABCDE1234F1Z5',
    'State code (first two digits of the GSTIN)': '24',
    Address: '1 Test Road, Rajkot',
    'Invoice prefix (1 to 3 capital letters or digits)': 'BT',
  };
  for (const [label, value] of Object.entries(values)) await page.getByLabel(label, { exact: true }).fill(value);
  await save.click();
  await expect(page.getByRole('status')).toHaveText('Saved.');
  await checkScreen(page, 'invoice details: saved');
  await page.reload();
  for (const [label, value] of Object.entries(values)) await expect(page.getByLabel(label, { exact: true })).toHaveValue(value);
  await expect(page.getByText('Not set up yet.')).toHaveCount(0);
});
