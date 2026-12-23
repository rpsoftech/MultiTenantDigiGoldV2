import { checkScreen } from '../../lib/a11y.mjs';
import { clearRateLimits, codeFrom, newPhone } from '../../lib/api.mjs';
import { expect, test } from '../../lib/fixtures.mjs';

test('sign in with a code, then sign out', async ({ page }) => {
  clearRateLimits();
  const phone = newPhone();
  await page.goto('/login?return=/buy');
  await checkScreen(page, 'sign in: number');

  await page.getByLabel('Mobile number').fill('123');
  await page.getByRole('button', { name: 'Send code' }).click();
  await expect(page.getByRole('alert')).toHaveText('Enter a valid 10 digit mobile number.');
  await checkScreen(page, 'sign in: bad number');

  await page.getByLabel('Mobile number').fill(phone);
  const { otp } = await codeFrom(phone, 'login', () => page.getByRole('button', { name: 'Send code' }).click());
  await expect(page.getByRole('status')).toHaveText('We sent a code to your phone.');
  await checkScreen(page, 'sign in: code');

  await page.getByLabel('Six digit code').fill(otp === '000000' ? '111111' : '000000');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('alert')).toHaveText('That code is wrong or has expired.');
  await checkScreen(page, 'sign in: wrong code');

  await page.getByLabel('Six digit code').fill(otp);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page).toHaveURL(/\/buy$/);
  await expect(page.getByRole('heading', { level: 2, name: 'Buy' })).toBeVisible();

  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page).toHaveURL(/\/login$/);
  await page.goto('/vault');
  await expect(page).toHaveURL(/\/login\?return=%2Fvault$/);
});
