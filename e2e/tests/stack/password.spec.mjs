// A staff member of this test's own changes their password. The shared owner's password is never touched.
import { checkScreen } from '../../lib/a11y.mjs';
import { call } from '../../lib/api.mjs';
import { addStaff } from '../../lib/shop-staff.mjs';
import { expect, signInStaff, test, useStaffSession } from '../../lib/staff.mjs';

test('a staff member changes their own password', async ({ page }) => {
  const member = await addStaff('counter_staff');
  const elsewhere = await signInStaff(member.email, member.password);
  await useStaffSession(page, await signInStaff(member.email, member.password));
  await page.goto('/admin/password');
  await expect(page.getByRole('heading', { name: 'Change password' })).toBeVisible();
  await checkScreen(page, 'password');

  const current = page.getByLabel('Current password');
  const next = page.getByLabel(/^New password \(/);
  const again = page.getByLabel('New password again');
  const save = page.getByRole('button', { name: 'Change password' });
  const fill = async (a, b, c) => {
    await current.fill(a);
    await next.fill(b);
    await again.fill(c);
    await save.click();
  };
  const says = (text) => expect(page.getByRole('alert')).toHaveText(text);
  const changed = 'a-second-staff-password';

  await save.click();
  await says('Fill in every field that is not optional.');
  await fill(member.password, 'short', 'short');
  await says(/10 characters/);
  await fill(member.password, changed, `${changed}x`);
  await says(/do not match|not the same/);
  await checkScreen(page, 'password: mismatch');
  await fill('not-the-password', changed, changed);
  await says(/current password/i);
  await checkScreen(page, 'password: wrong current');
  // A wrong current password does not sign the person out.
  await expect(page).toHaveURL(/\/admin\/password$/);
  await fill(member.password, member.password, member.password);
  await says(/different|same/i);

  await page.route('**/v1/auth/staff/password', (route) =>
    route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'internal error' } } }),
  );
  await fill(member.password, changed, changed);
  await says('Something went wrong. Please try again.');
  await page.unroute('**/v1/auth/staff/password');

  await fill(member.password, changed, changed);
  await expect(page.getByRole('status')).toHaveText('Password changed.');
  await expect(current).toHaveValue('');
  await expect(next).toHaveValue('');
  await checkScreen(page, 'password: changed');

  await expect(signInStaff(member.email, member.password)).rejects.toThrow('401');
  expect((await signInStaff(member.email, changed)).access_token).toBeTruthy();
  // The other device is signed out, this one is not.
  await expect(call('GET', '/v1/auth/me', { token: elsewhere.access_token })).rejects.toThrow('401');
  await page.reload();
  await expect(page).toHaveURL(/\/admin\/password$/);
  await fill(changed, member.password, member.password);
  await expect(page.getByRole('status')).toHaveText('Password changed.');
});
