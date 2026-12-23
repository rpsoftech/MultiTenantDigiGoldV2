import { checkScreen } from '../../lib/a11y.mjs';
import { expect, test } from '../../lib/fixtures.mjs';

// The api has no balance, passbook, SIP or purchase route yet, and the production build says so.
const NOT_AVAILABLE = 'This is not available yet.';

test('vault', async ({ signedIn: page }) => {
  await page.goto('/vault');
  await expect(page.getByRole('heading', { name: 'Your gold and silver' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Passbook' })).toBeVisible();
  await expect(page.getByRole('alert')).toHaveText([NOT_AVAILABLE, NOT_AVAILABLE]);
  await checkScreen(page, 'vault');
});

test('savings plan', async ({ signedIn: page }) => {
  await page.goto('/sip');
  await expect(page.getByRole('heading', { name: 'Savings plan' })).toBeVisible();
  await expect(page.getByRole('alert')).toHaveText(NOT_AVAILABLE);
  await checkScreen(page, 'sip');
  await page.getByLabel('Amount in rupees per day').fill('abc');
  await page.getByRole('button', { name: 'Start SIP' }).click();
  await expect(page.getByRole('alert').last()).toHaveText('Enter an amount in rupees, for example 5000.');
  await checkScreen(page, 'sip: bad amount');
});

test('buy: a locked price from the server, which expires', async ({ signedIn: page }) => {
  await page.clock.install();
  await page.goto('/buy');
  // 7,200.00 a gram plus 3% GST.
  await expect(page.getByText('Live rate')).toContainText('₹7,416.00');
  await checkScreen(page, 'buy');

  await page.getByLabel('Amount in rupees').fill('x');
  await page.getByRole('button', { name: 'Get price' }).click();
  await expect(page.getByRole('alert')).toHaveText('Enter an amount in rupees, for example 5000.');
  await checkScreen(page, 'buy: bad amount');

  await page.getByLabel('Amount in rupees').fill('7416');
  await page.getByRole('button', { name: 'Get price' }).click();
  await expect(page.getByText('1.000 g')).toBeVisible();
  await expect(page.getByRole('timer')).toContainText('Price locked for');
  await checkScreen(page, 'buy: locked price');

  await page.getByRole('button', { name: 'Confirm and pay' }).click();
  await expect(page.getByRole('alert')).toHaveText(NOT_AVAILABLE);
  await checkScreen(page, 'buy: confirm');

  await page.clock.fastForward('03:00');
  await expect(page.getByRole('alert')).toHaveText('This price has expired. Get a new price to continue.');
  await expect(page.getByRole('button', { name: 'Confirm and pay' })).toBeDisabled();
  await checkScreen(page, 'buy: price expired');
  await page.getByRole('button', { name: 'Get a new price' }).click();
  await expect(page.getByLabel('Amount in rupees')).toBeVisible();
});

test('buy: a closed market stops the price', async ({ signedIn: page }) => {
  // The test shop has a fixed price, which trades at any hour, so the closed answer is put in by the test.
  await page.route('**/v1/rates', (route) =>
    route.fulfill({ json: { rates: [{ metal: 'gold', available: false, reason: 'market_closed' }] } }),
  );
  await page.goto('/buy');
  await expect(page.getByRole('alert')).toHaveText('The market is closed. Prices will be back when it opens.');
  await expect(page.getByRole('button', { name: 'Get price' })).toBeDisabled();
  await checkScreen(page, 'buy: market closed');
});

test('redeem: a code to show at the counter', async ({ signedIn: page }) => {
  await page.goto('/withdraw');
  await expect(page.getByRole('heading', { name: 'Redeem at the shop' })).toBeVisible();
  await checkScreen(page, 'redeem');

  const quantity = page.getByLabel('Quantity in grams');
  const submit = page.getByRole('button', { name: 'Get code' });
  await quantity.fill('none');
  await submit.click();
  await expect(page.getByRole('alert')).toHaveText('Enter a weight in grams, for example 2.5.');
  await checkScreen(page, 'redeem: bad quantity');

  await quantity.fill('5000');
  await submit.click();
  await expect(page.getByRole('alert')).toHaveText('You do not have enough balance for this.');
  await checkScreen(page, 'redeem: not enough');

  // Small, so the four runs of one customer stay far from the fraud check on large redemptions.
  await quantity.fill('0.1');
  await submit.click();
  await expect(page.getByText('Show this code at the counter.')).toBeVisible();
  await expect(page.locator('.cs-otp')).toHaveText(/^\d{6}$/);
  await expect(page.getByRole('timer')).toContainText('Code valid for');
  await checkScreen(page, 'redeem: code');
  await page.getByRole('button', { name: 'New request' }).click();
  await expect(quantity).toHaveValue('');
});
