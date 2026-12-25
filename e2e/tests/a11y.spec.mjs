import { test, expect } from '@playwright/test';
import { findFailures } from '../lib/a11y.mjs';

// Grey on white, below 4.5:1, at a place which is a known failure when it is in the page itself.
const FAINT = '<header><nav><a href="/x" style="color:#bbb;background:#fff">Faint link</a></nav></header>';
const doc = (body) => `<!doctype html><html lang="en"><head><title>t</title></head><body>${body}</body></html>`;

test('a known failure in the page is named by its entry', async ({ page }) => {
  await page.setContent(doc(FAINT));
  expect(await findFailures(page)).toEqual(['color-contrast at header nav a']);
});

test('a failure inside a frame is new, with the path to it', async ({ page }) => {
  await page.setContent(doc('<iframe title="inner"></iframe>'));
  await page.locator('iframe').evaluate((frame, html) => (frame.srcdoc = html), doc(FAINT));
  await expect(page.frameLocator('iframe').locator('a')).toBeVisible();
  expect(await findFailures(page)).toEqual([expect.stringMatching(/^NEW color-contrast .* at iframe >> /)]);
});

test('a failure inside a shadow root is new, with the path to it', async ({ page }) => {
  await page.setContent(doc('<div id="host"></div>'));
  await page.locator('#host').evaluate((host, html) => (host.attachShadow({ mode: 'open' }).innerHTML = html), FAINT);
  expect(await findFailures(page)).toEqual([expect.stringMatching(/^NEW color-contrast .* at #host >> /)]);
});
