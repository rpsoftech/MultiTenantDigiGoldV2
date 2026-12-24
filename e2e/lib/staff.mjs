// Staff sessions for the owner and counter screen tests.
import { call, clearRateLimits } from './api.mjs';
import { OWNER_EMAIL, OWNER_PASSWORD } from './compose.mjs';
import { test as base } from './fixtures.mjs';

export { expect } from './fixtures.mjs';

export function signInStaff(email = OWNER_EMAIL, password = OWNER_PASSWORD) {
  clearRateLimits();
  return call('POST', '/v1/auth/staff/login', { body: { email, password } });
}

/** Puts a staff session into the page before its first script runs, once, so signing out stays signed out. */
export function useStaffSession(page, tokens) {
  return page.addInitScript((value) => {
    if (!window.name) sessionStorage.setItem('dg.staff.session', value);
    window.name = 'seeded';
  }, JSON.stringify(tokens));
}

export const test = base.extend({
  // A fresh sign in for each test: a refresh token works once, so sessions are not shared.
  ownerPage: async ({ page }, use) => {
    await useStaffSession(page, await signInStaff());
    await use(page);
  },
});
