import AxeBuilder from '@axe-core/playwright';
import { expect } from '@playwright/test';

const WCAG = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'];

/**
 * Failures the app has today. `selector` says where one applies: it is expected on every checked screen that shows
 * a matching element (at phone width only when `phoneOnly`, and not on the screens named by `except`). The check compares exactly, so a new failure fails the
 * run, and so does a listed one that no longer happens: remove an entry together with its fix.
 */
export const KNOWN = [
  // White header links on the default gold theme are below 4.5:1.
  { rule: 'color-contrast', selector: 'header nav a' },
  // The hero subtitle, white on the same gold.
  { rule: 'color-contrast', selector: '.hero.v-banner .copy p' },
  // The wrapped header links are closer than 24px at phone width.
  { rule: 'target-size', selector: 'header nav a', phoneOnly: true, except: /^demo preview/ },
];

const label = (rule, selector) => `${rule} at ${selector}`;

/**
 * The WCAG 2.2 A and AA failures on the screen: a KNOWN one by its label, any other as NEW.
 * @param {import('@playwright/test').Page} page
 */
export async function findFailures(page) {
  const { violations } = await new AxeBuilder({ page }).withTags(WCAG).analyze();
  const found = new Set();
  for (const violation of violations) {
    for (const node of violation.nodes) {
      // An element inside a frame or a shadow root comes as a path of selectors, which is not one selector. No known
      // failure is in either, so such an element is always new.
      const [target, ...inner] = node.target;
      let known;
      if (!inner.length && typeof target === 'string') {
        for (const entry of KNOWN.filter((k) => k.rule === violation.id)) {
          if (await page.locator(target).first().evaluate((el, s) => el.matches(s), entry.selector)) known = entry;
        }
      }
      const path = node.target.flat().join(' >> ');
      found.add(known ? label(known.rule, known.selector) : `NEW ${violation.id} (${violation.help}) at ${path}`);
    }
  }
  return [...found].sort();
}

/**
 * Checks the screen as it is now against WCAG 2.2 A and AA, and that it does not scroll sideways.
 * @param {import('@playwright/test').Page} page
 * @param {string} screen
 */
export async function checkScreen(page, screen) {
  const found = await findFailures(page);
  const phone = page.viewportSize().width < 600;
  const expected = [];
  for (const entry of KNOWN) {
    if ((!entry.phoneOnly || phone) && !entry.except?.test(screen) && (await page.locator(entry.selector).count())) {
      expected.push(label(entry.rule, entry.selector));
    }
  }
  expect.soft(found, `accessibility of "${screen}"`).toEqual(expected.sort());
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect.soft(overflow, `"${screen}" scrolls sideways`).toBeLessThanOrEqual(0);
}
