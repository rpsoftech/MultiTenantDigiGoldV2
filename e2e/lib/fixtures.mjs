import { test as base, expect } from '@playwright/test';
import { signInCustomer, creditAtCounter } from './api.mjs';

export { expect };

/** Fails a test on any script error in the page, which a screen can hide while still looking right. */
export const test = base.extend({
  page: async ({ page }, use) => {
    const errors = [];
    page.on('pageerror', (error) => errors.push(error.message));
    await use(page);
    expect(errors, 'script errors in the page').toEqual([]);
  },
  // One customer per worker, with 5 g or so of gold.
  customer: [
    async ({}, use) => {
      const customer = await signInCustomer();
      await creditAtCounter(customer, 4_000_000);
      await use(customer);
    },
    { scope: 'worker' },
  ],
  // A page that already holds that customer's session.
  signedIn: async ({ page, customer }, use) => {
    await page.addInitScript((tokens) => {
      if (!window.name) sessionStorage.setItem('dg.customer.session', tokens);
      window.name = 'seeded';
    }, JSON.stringify(customer.tokens));
    await use(page);
  },
});
