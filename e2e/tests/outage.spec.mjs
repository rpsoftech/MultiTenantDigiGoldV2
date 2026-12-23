import { checkScreen } from '../lib/a11y.mjs';
import { compose } from '../lib/compose.mjs';
import { expect, test } from '../lib/fixtures.mjs';

test.afterAll(() => {
  compose(['up', '-d', '--wait', 'api']);
});

test('the shop says so when the api is down', async ({ page }) => {
  // The web server remembers the shop's host, then loses the api.
  await page.goto('/');
  compose(['stop', 'api']);
  for (const width of [1280, 360]) {
    for (const colorScheme of ['light', 'dark']) {
      await page.setViewportSize({ width, height: 780 });
      await page.emulateMedia({ colorScheme });
      const response = await page.goto('/');
      expect(response?.status()).toBe(503);
      await expect(page.getByText('We could not load this shop. Please try again shortly.')).toBeVisible();
      await checkScreen(page, 'shop unavailable');
    }
  }
});
