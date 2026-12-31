// The platform screens. The demo build has no platform api, so the answers are put in by the test.
import { checkScreen } from '../../lib/a11y.mjs';
import { expect, test } from '../../lib/fixtures.mjs';

const at = '2026-12-01T10:00:00Z';
const tenant = {
  uuid: '11111111-1111-4111-8111-111111111111', name: 'Asha Jewellers', status: 'active', plan: 'subscription',
  platform_default: false, domains: ['a-rather-long-shop-name.example.com'], created_at: at,
};
const version = { version: 2, schema_version: 1, live: true, published_at: at, config: { pages: {} } };
const ticket = {
  uuid: 'k1', tenant_uuid: tenant.uuid, subject: 'Price is not updating', status: 'open', last_activity_at: at,
  messages: [{ uuid: 'm1', author_type: 'tenant_staff', body: 'Please look.', created_at: at }],
};
const ANSWERS = {
  '/auth/me': { uuid: 'u1', email: 'god@platform.example', role: 'god', reverified: false },
  '/admins': { items: [{ uuid: 'u2', email: 'support@platform.example', role: 'support', active: true, two_factor: true, created_at: at }] },
  '/tenants': { items: [tenant] },
  [`/tenants/${tenant.uuid}`]: tenant,
  [`/tenants/${tenant.uuid}/page-config`]: version,
  [`/tenants/${tenant.uuid}/page-config/versions`]: { items: [version] },
  [`/tenants/${tenant.uuid}/provider-configs`]: {
    items: [{ uuid: 'p1', kind: 'vendor', provider: 'vendor_platform', status: 'active', hint: '****9f3a', version: 1, rotated_at: at }],
  },
  [`/tenants/${tenant.uuid}/impersonations`]: {
    uuid: 'i1', access_token: 'demo-impersonation-token', access_expires_at: '2099-01-01T00:00:00Z',
  },
  '/support/tickets': { items: [ticket] },
  '/support/tickets/k1': ticket,
};

test.beforeEach(async ({ page }) => {
  await page.route('**/platform/v1/**', (route) =>
    route.fulfill({ json: ANSWERS[new URL(route.request().url()).pathname.replace('/platform/v1', '')] }));
});

test('platform sign in', async ({ page }) => {
  await page.goto('/platform/login');
  await expect(page.getByRole('button', { name: 'Sign in' })).toBeVisible();
  await checkScreen(page, 'demo platform sign in');
});

test.describe('signed in', () => {
  test.beforeEach(async ({ page }) => {
    await page.addInitScript(() => {
      const session = { access_token: 'demo', access_expires_at: '2027-01-01T00:00:00Z', role: 'god', uuid: 'demo' };
      sessionStorage.setItem('dg.platform.session', JSON.stringify(session));
    });
  });

  test('tenants and one tenant', async ({ page }) => {
    await page.goto('/platform');
    await expect(page.getByRole('link', { name: 'Asha Jewellers' })).toBeVisible();
    await checkScreen(page, 'demo platform tenants');
    await page.getByRole('link', { name: 'Asha Jewellers' }).click();
    await expect(page.getByRole('button', { name: 'Start impersonation' })).toBeVisible();
    await checkScreen(page, 'demo platform tenant');
    await page.getByLabel('Reason').fill('price setup');
    await page.getByRole('button', { name: 'Start impersonation' }).click();
    await expect(page.getByRole('button', { name: 'End impersonation' })).toBeVisible();
    await expect(page.getByText('demo-impersonation-token')).toBeVisible();
    await checkScreen(page, 'demo platform impersonation');
  });

  test('appearance and providers', async ({ page }) => {
    await page.goto(`/platform/tenants/${tenant.uuid}/appearance`);
    await expect(page.getByRole('button', { name: 'Save as live' })).toBeVisible();
    await checkScreen(page, 'demo platform appearance');
    await page.goto(`/platform/tenants/${tenant.uuid}/providers`);
    await expect(page.getByText('****9f3a')).toBeVisible();
    await checkScreen(page, 'demo platform providers');
  });

  test('accounts and tickets', async ({ page }) => {
    await page.goto('/platform/admins');
    await expect(page.getByText('support@platform.example')).toBeVisible();
    await checkScreen(page, 'demo platform accounts');
    await page.goto('/platform/tickets');
    await page.getByRole('button', { name: 'Price is not updating' }).click();
    await expect(page.getByRole('button', { name: 'Send reply' })).toBeVisible();
    await checkScreen(page, 'demo platform ticket');
  });
});
