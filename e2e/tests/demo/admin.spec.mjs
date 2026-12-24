// The owner's integration screens. The demo build has no staff api, so the answers are put in by the test.
import { checkScreen } from '../../lib/a11y.mjs';
import { expect, test } from '../../lib/fixtures.mjs';

const at = '2026-12-01T10:00:00Z';
const ANSWERS = {
  'provider-configs': {
    items: [{ uuid: 'p1', kind: 'payment', provider: 'razorpay', status: 'active', hint: '****9f3a', version: 1, rotated_at: at }],
  },
  'api-keys': {
    scopes: ['webhooks:read', 'webhooks:write'],
    items: [{ uuid: 'k1', name: 'ERP sync', prefix: 'abcd1234', scopes: ['webhooks:read'], status: 'active', created_at: at }],
  },
  webhooks: {
    event_types: [{ type: 'event.failed', subscribable: true }],
    items: [{
      uuid: 'w1', url: 'https://erp.example.com/a/rather/long/address/that/has/to/wrap/on/a/phone', description: 'ERP',
      event_types: [], status: 'active', secret_hint: '****beef', secret_version: 1, rotated_at: at, created_at: at,
    }],
  },
  'webhook-deliveries': {
    items: [{
      uuid: 'd1', endpoint_uuid: 'w1', event_id: 'e1', event_type: 'event.failed', status: 'failed', attempts: 3, resends: 0,
      last_status_code: 500, last_error: 'http_status', created_at: at,
    }],
  },
};

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    const tokens = { access_token: 'demo', refresh_token: 'demo', subject: { type: 'staff', uuid: 'demo' } };
    sessionStorage.setItem('dg.staff.session', JSON.stringify(tokens));
  });
  await page.route('**/v1/admin/**', (route) =>
    route.fulfill({ json: ANSWERS[new URL(route.request().url()).pathname.split('/')[3]] }));
});

test('provider accounts', async ({ page }) => {
  await page.goto('/admin/provider-configs');
  await expect(page.getByText('****9f3a')).toBeVisible();
  await checkScreen(page, 'demo provider accounts');
  await page.getByRole('button', { name: 'Remove these details' }).click();
  await checkScreen(page, 'demo provider accounts: remove');
});

test('webhooks and deliveries', async ({ page }) => {
  await page.goto('/admin/webhooks');
  await expect(page.getByRole('button', { name: 'Send again' })).toBeVisible();
  await checkScreen(page, 'demo webhooks');
});

test('api keys', async ({ page }) => {
  await page.goto('/admin/api-keys');
  await expect(page.getByRole('heading', { level: 2, name: 'ERP sync' })).toBeVisible();
  await checkScreen(page, 'demo api keys');
});

test('change password', async ({ page }) => {
  await page.goto('/admin/password');
  await page.getByRole('button', { name: 'Change password' }).click();
  await expect(page.getByRole('alert')).toHaveText('Fill in every field that is not optional.');
  await checkScreen(page, 'demo change password');
});

test('forgot and reset password', async ({ page }) => {
  await page.goto('/admin/forgot');
  await expect(page.getByRole('button', { name: 'Send link' })).toBeVisible();
  await checkScreen(page, 'demo forgot password');
  await page.goto('/admin/reset#token=pr_demo');
  await expect(page.getByRole('button', { name: 'Set password' })).toBeVisible();
  await checkScreen(page, 'demo reset password');
});
