// The screens that need routes the api does not have yet, on the demo build.
import { checkScreen } from '../../lib/a11y.mjs';
import { expect, test } from '../../lib/fixtures.mjs';

test.beforeEach(async ({ page }) => {
  // The demo build keeps data in memory; only sign in would call an api, so a session is put in place.
  await page.addInitScript(() => {
    const tokens = { access_token: 'demo', refresh_token: 'demo', subject: { type: 'customer', uuid: 'demo' } };
    sessionStorage.setItem('dg.customer.session', JSON.stringify(tokens));
  });
});

test('balance and passbook with entries', async ({ page }) => {
  await page.goto('/vault');
  await expect(page.getByRole('definition').first()).toHaveText('2.500 g');
  await expect(page.getByRole('cell', { name: 'Bought at the counter' })).toBeVisible();
  await checkScreen(page, 'demo vault');
});

test('savings plan with a plan', async ({ page }) => {
  await page.goto('/sip');
  await page.getByLabel('Amount in rupees per day').fill('100');
  await page.getByRole('button', { name: 'Start SIP' }).click();
  await expect(page.getByRole('listitem').filter({ hasText: 'Active' })).toContainText('₹100.00');
  await checkScreen(page, 'demo sip');
});

test('draft preview', async ({ page }) => {
  await page.goto('/admin/preview');
  const save = page.getByRole('button', { name: 'Save draft' });
  await expect(save).toBeEnabled();
  await checkScreen(page, 'demo preview');
  await page.getByLabel('Header style').selectOption('centered');
  await save.click();
  await expect(page.getByRole('status')).toHaveText('Draft saved.');
  await page.getByRole('button', { name: 'Publish' }).click();
  await expect(page.getByRole('status')).toHaveText('Published.');
  await checkScreen(page, 'demo preview: published');
});
