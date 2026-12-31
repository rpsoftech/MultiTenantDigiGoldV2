import { checkScreen } from '../../lib/a11y.mjs';
import { expect, test } from '../../lib/fixtures.mjs';

// The test shop has stored no payment gateway keys.
const NO_GATEWAY = 'This shop does not take online payments yet. You can buy at the shop.';

test('vault', async ({ signedIn: page }) => {
  await page.goto('/vault');
  await expect(page.getByRole('heading', { name: 'Your gold and silver' })).toBeVisible();
  // Rs 40,000 paid at the counter at 7,416.00 a gram with GST. Redemption codes asked for by other tests take nothing.
  await expect(page.getByRole('definition')).toHaveText(['5.393 g', '0.000 g']);
  await expect(page.getByRole('heading', { name: 'Passbook' })).toBeVisible();
  const entry = page.getByRole('row').filter({ hasText: 'Bought at the counter' });
  await expect(entry).toHaveCount(1);
  await expect(entry).toContainText('5.393 g');
  await expect(page.getByRole('alert')).toHaveCount(0);
  await checkScreen(page, 'vault');
});

test('savings plan: start, pause, resume and cancel', async ({ signedIn: page }) => {
  await page.goto('/sip');
  await expect(page.getByRole('heading', { name: 'Savings plan' })).toBeVisible();
  const amount = page.getByLabel('Amount in rupees per debit');
  const start = page.getByRole('button', { name: 'Start SIP' });
  const plans = page.getByRole('listitem').filter({ hasText: '₹100.00' });
  await expect(start).toBeEnabled();
  await expect(plans).toHaveCount(0);
  await expect(page.getByRole('alert')).toHaveCount(0);
  await checkScreen(page, 'sip');

  await amount.fill('abc');
  await start.click();
  await expect(page.getByRole('alert')).toHaveText('Enter an amount in rupees, for example 5000.');
  await checkScreen(page, 'sip: bad amount');

  await amount.fill('100');
  await start.click();
  await expect(plans).toContainText('Active');
  await checkScreen(page, 'sip: active');

  await plans.getByRole('button', { name: 'Pause' }).click();
  await expect(plans).toContainText('Paused');
  await checkScreen(page, 'sip: paused');
  await plans.getByRole('button', { name: 'Resume' }).click();
  await expect(plans).toContainText('Active');

  await plans.getByRole('button', { name: 'Cancel plan' }).click();
  await checkScreen(page, 'sip: confirm cancel');
  await plans.getByRole('button', { name: 'Yes, cancel this plan' }).click();
  await expect(plans).toContainText('Cancelled');
  // The server kept it, and a cancelled plan offers nothing more.
  await page.reload();
  await expect(plans).toContainText('Cancelled');
  await expect(plans.getByRole('button')).toHaveCount(0);
  await checkScreen(page, 'sip: cancelled');
});

test('savings plan: a monthly plan shows its next debit', async ({ signedIn: page }) => {
  await page.goto('/sip');
  // An amount no other test uses, so this plan is found among the customer's cancelled ones.
  const plans = page.getByRole('listitem').filter({ hasText: '₹130.00' }).filter({ hasText: 'Active' });
  await page.getByLabel('Amount in rupees per debit').fill('130');
  await expect(page.getByLabel('Day of the month')).toHaveCount(0);
  await page.getByLabel('How often').selectOption('monthly');
  await page.getByLabel('Day of the month').selectOption('15');
  const first = (await page.locator('.cs-first-debit strong').textContent()).trim();
  await checkScreen(page, 'sip: monthly form');

  await page.getByRole('button', { name: 'Start SIP' }).click();
  // The date the form promised is the one the server chose.
  await expect(plans).toContainText(`Every month · on day 15 · Active · Next debit: ${first}`);
  await checkScreen(page, 'sip: monthly plan');
  await plans.getByRole('button', { name: 'Cancel plan' }).click();
  await plans.getByRole('button', { name: 'Yes, cancel this plan' }).click();
  await expect(plans).toHaveCount(0);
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
  await expect(page.getByRole('alert')).toHaveText(NO_GATEWAY);
  await checkScreen(page, 'buy: no gateway');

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
