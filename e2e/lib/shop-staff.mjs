// Staff accounts and second step codes for the shop screen tests. Every account is new, so reruns never collide.
import { createHmac, randomUUID } from 'node:crypto';
import { call } from './api.mjs';
import { signInStaff } from './staff.mjs';

// Test value for accounts in a database that exists only while the tests run.
export const STAFF_PASSWORD = 'browser-test-staff-password';

export const newEmail = () => `shop-${randomUUID().slice(0, 12)}@example.test`;

export async function addStaff(role = 'counter_staff', password = STAFF_PASSWORD) {
  const { access_token } = await signInStaff();
  const body = { email: newEmail(), role, password };
  return { ...(await call('POST', '/v1/admin/staff', { token: access_token, body })), password };
}

/** The authenticator code (RFC 6238, SHA-1, 30 s, six digits) of a base32 secret, `ahead` steps from now. */
export function totp(secret, ahead = 0) {
  let bits = '';
  for (const c of secret.replace(/=+$/, '')) bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0');
  const key = Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30000) + ahead));
  const mac = createHmac('sha1', key).update(counter).digest();
  const at = mac[mac.length - 1] & 0xf;
  return String((mac.readUInt32BE(at) & 0x7fffffff) % 1_000_000).padStart(6, '0');
}

/** Turns the second step on for an account, the way its holder would. Returns the secret. */
export async function enrollSecondStep(member) {
  const { access_token } = await signInStaff(member.email, member.password);
  const { secret } = await call('POST', '/v1/auth/staff/totp/setup', { token: access_token });
  await call('POST', '/v1/auth/staff/totp/confirm', { token: access_token, body: { code: totp(secret) } });
  return secret;
}

/** Today in India, as a date input takes it. */
export const istDate = (daysAgo = 0) => new Date(Date.now() + 5.5 * 3600e3 - daysAgo * 86400e3).toISOString().slice(0, 10);
