// The api calls the tests need to prepare data. They go through the proxy, the way a browser does.
import { randomUUID } from 'node:crypto';
import http from 'node:http';
import { loggedCodes } from '../../deploy/smoke/smoke.mjs';
import { compose, OWNER_EMAIL, OWNER_PASSWORD, SHOP_HOST } from './compose.mjs';

export function call(method, path, { token, body, key, host = SHOP_HOST } = {}) {
  const data = body === undefined ? undefined : JSON.stringify(body);
  const headers = { Host: host, Accept: 'application/json' };
  if (token) headers.Authorization = `Bearer ${token}`;
  if (key) headers['Idempotency-Key'] = key;
  if (data) Object.assign(headers, { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(data) });
  return new Promise((resolve, reject) => {
    const req = http.request({ host: '127.0.0.1', port: 80, method, path, headers, timeout: 15000 }, (res) => {
      let text = '';
      res.setEncoding('utf8');
      res.on('data', (d) => (text += d));
      res.on('end', () => {
        if (res.statusCode >= 300) return reject(new Error(`${method} ${path}: HTTP ${res.statusCode} ${text}`));
        resolve(text ? JSON.parse(text) : {});
      });
    });
    req.on('timeout', () => req.destroy(new Error(`${method} ${path}: no answer`)));
    req.on('error', reject);
    req.end(data);
  });
}

/** A ten digit mobile number nobody used before in this run, so limits per number never add up. */
export const newPhone = () => `9${String(Math.floor(Math.random() * 1e9)).padStart(9, '0')}`;

const codes = (phone, purpose) => loggedCodes(compose(['logs', '--no-log-prefix', '--no-color', '--tail', '200', 'worker']), phone, purpose);

/** Runs trigger, which makes the server send a code, and returns that code from the worker's log. */
export async function codeFrom(phone, purpose, trigger) {
  const before = new Set(codes(phone, purpose).map((c) => c.line));
  const result = await trigger();
  const deadline = Date.now() + 30000;
  while (Date.now() < deadline) {
    const fresh = codes(phone, purpose).filter((c) => !before.has(c.line));
    if (fresh.length) return { result, otp: fresh.at(-1).otp };
    await new Promise((resolve) => setTimeout(resolve, 500));
  }
  throw new Error(`no ${purpose} code in the worker log`);
}

export async function signInCustomer() {
  clearRateLimits();
  const phone = newPhone();
  const { otp } = await codeFrom(phone, 'login', () => call('POST', '/v1/auth/customer/otp/request', { body: { phone } }));
  const tokens = await call('POST', '/v1/auth/customer/otp/verify', { body: { phone, otp } });
  return { phone, tokens };
}

/** Gives a customer the name an invoice needs. */
export async function nameCustomer(customer) {
  await call('PUT', '/v1/profile', { token: customer.tokens.access_token, body: { first_name: 'Asha', last_name: 'Patil' } });
}

/** Puts metal in a customer's wallet the only way the product has today: cash at the counter. */
export async function creditAtCounter(customer, amountPaise) {
  const { access_token: owner } = await call('POST', '/v1/auth/staff/login', {
    body: { email: OWNER_EMAIL, password: OWNER_PASSWORD },
  });
  const body = { customer_uuid: customer.tokens.subject.uuid, metal: 'gold', amount_paise: amountPaise };
  const { result, otp } = await codeFrom(customer.phone, 'counter_credit', () =>
    call('POST', '/v1/counter/credits', { token: owner, key: `e2e-${randomUUID()}`, body }),
  );
  await call('POST', `/v1/counter/credits/${result.uuid}/confirm`, { token: owner, body: { otp } });
}

/**
 * Sign in codes are limited to 20 per address in 15 minutes, and every test comes from one address. The counters of
 * this throwaway database are cleared, so a rerun or a restarted worker does not meet the limit.
 */
export function clearRateLimits() {
  compose(['exec', '-T', 'postgres', 'psql', '-v', 'ON_ERROR_STOP=1', '-q', '-U', 'digigold', '-d', 'digigold', '-c', 'DELETE FROM auth_rate_events']);
}
