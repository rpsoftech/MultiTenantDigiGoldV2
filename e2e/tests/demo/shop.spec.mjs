// The owner's shop screens. The demo build has no staff api, so the answers are put in by the test.
import { checkScreen } from '../../lib/a11y.mjs';
import { expect, test } from '../../lib/fixtures.mjs';

const at = '2026-12-01T10:00:00Z';
const period = {
  from: at, to: at, purchases: { count: 1, amount_paise: 150000, gold_mg: 1500, silver_mg: 0 },
  by_type: [{ type: 'buy_online', metal: 'gold', count: 1, amount_paise: 150000, quantity_mg: 1500, reversed_count: 0 }],
};
const day = { date: '2026-12-01', count: 1, amount_paise: 10000, by_outcome: [] };
const ANSWERS = {
  '/v1/admin/metrics': { today: period, week: period, month: period, year: period },
  '/v1/admin/sips/summary': { today: day, tomorrow: day },
  '/v1/admin/sips': {
    items: [{
      uuid: 's1', customer_uuid: 'c1', customer_name: 'Asha', customer_phone: '+919999999999', metal: 'gold',
      amount_paise: 10000, frequency: 'daily', run_time: '10:00', status: 'active', failure_count: 0, created_at: at,
    }],
    next_before: '',
  },
  '/v1/admin/staff': {
    items: [{ uuid: 'u1', email: 'counter@shop.example', role: 'counter_staff', active: true, two_factor: true, created_at: at }],
  },
  '/v1/admin/exports': {
    items: [{ uuid: 'x1', kind: 'nightly', date: '2026-12-01', status: 'completed', size_bytes: 10, created_at: at, expires_at: at }],
  },
};

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    const tokens = { access_token: 'demo', refresh_token: 'demo', subject: { type: 'staff', uuid: 'demo' } };
    sessionStorage.setItem('dg.staff.session', JSON.stringify(tokens));
  });
  await page.route('**/v1/admin/**', (route) => route.fulfill({ json: ANSWERS[new URL(route.request().url()).pathname] }));
});

test('dashboard', async ({ page }) => {
  await page.goto('/admin/dashboard');
  await expect(page.getByRole('heading', { level: 2, name: 'This year' })).toBeVisible();
  await checkScreen(page, 'demo dashboard');
});

test('shop sips', async ({ page }) => {
  await page.goto('/admin/sips');
  await expect(page.getByText('Asha')).toBeVisible();
  await checkScreen(page, 'demo shop sips');
});

test('transaction export', async ({ page }) => {
  await page.goto('/admin/transactions');
  await expect(page.getByRole('button', { name: 'Download CSV' })).toBeVisible();
  await checkScreen(page, 'demo transaction export');
});

test('staff', async ({ page }) => {
  await page.goto('/admin/staff');
  await expect(page.getByRole('heading', { level: 2, name: 'counter@shop.example' })).toBeVisible();
  await checkScreen(page, 'demo staff');
});

test('data exports', async ({ page }) => {
  await page.goto('/admin/exports');
  await expect(page.getByRole('button', { name: 'Get download link' })).toBeVisible();
  await checkScreen(page, 'demo data exports');
});
