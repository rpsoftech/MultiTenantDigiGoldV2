import { checkScreen } from '../../lib/a11y.mjs';
import { RATE_PAISE_G, SHOP_NAME } from '../../lib/compose.mjs';
import { expect, test } from '../../lib/fixtures.mjs';

test('the home page shows the shop from the api, rendered on the server', async ({ page }) => {
  const response = await page.goto('/');
  expect(response?.status()).toBe(200);
  expect(await response?.text()).toContain(SHOP_NAME);
  await expect(page.getByRole('link', { name: SHOP_NAME })).toBeVisible();
  await expect(page.getByRole('heading', { level: 1, name: 'Save in gold, a little every day' })).toBeVisible();
  await checkScreen(page, 'home');
  await page.getByRole('link', { name: 'Start saving' }).click();
  await expect(page).toHaveURL(/\/login\?return=%2Fbuy$/);
});

test('a host no shop owns gets no shop', async ({ page }) => {
  await page.goto('http://nobody.localhost/');
  await expect(page.getByText('This shop is not available.')).toBeVisible();
  await checkScreen(page, 'shop not found');
});

for (const path of ['/vault', '/buy', '/sip', '/withdraw']) {
  test(`${path} asks a signed out visitor to sign in`, async ({ page }) => {
    await page.goto(path);
    await expect(page.getByRole('heading', { level: 1, name: 'Sign in' })).toBeVisible();
    expect(new URL(page.url()).searchParams.get('return')).toBe(path);
  });
}

test('the demo only preview route is not in the production build', async ({ page }) => {
  await page.goto('/admin/preview');
  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByText('Live preview')).toHaveCount(0);
});

test('the api answers with the price the shop set', async ({ page }) => {
  await page.goto('/');
  const rates = await page.evaluate(() => fetch('/v1/rates').then((r) => r.json()));
  expect(rates.rates.find((r) => r.metal === 'gold').base_rate_paise_g).toBe(RATE_PAISE_G);
});
