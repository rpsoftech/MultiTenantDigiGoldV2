#!/usr/bin/env node
// Smoke test for a deployed staging stack. Settings and usage: docs/smoke-test.md.
// Node 22 or newer, no packages. It never prints or writes a password, code, token or secret.
import { exec } from 'node:child_process';
import { createHmac, randomUUID } from 'node:crypto';
import http from 'node:http';
import https from 'node:https';
import { createInterface } from 'node:readline/promises';
import { pathToFileURL } from 'node:url';

export const EXIT = { passed: 0, failed: 1, refused: 2, incomplete: 3 };

const WEBHOOK_DESCRIPTION = 'smoke test';
const LOOPBACK = new Set(['localhost', '127.0.0.1', '[::1]']);

// Answers that mean the stack is not set up (or not open) for a step, so it could not be run.
const BLOCKERS = {
  market_closed: 'the market is closed',
  stale_rate: 'the vendor rate is old: push a rate to the rates service',
  rates_unavailable: 'no vendor rate is available: check the rates service',
  not_configured: 'the shop has no price settings for this metal',
  payment_not_configured: 'the shop has no payment gateway keys',
  kyc_required: 'the amount needs a verified customer: lower SMOKE_AMOUNT_PAISE',
  over_limit: 'the amount is over the limit: lower SMOKE_AMOUNT_PAISE',
  below_minimum: 'the amount is under the shop minimum: raise SMOKE_AMOUNT_PAISE',
  too_small: 'the amount buys less than a milligram: raise SMOKE_AMOUNT_PAISE',
  daily_cash_limit: 'the test customer reached the daily cash limit: use another SMOKE_PHONE or wait a day',
  rate_limited: 'too many attempts: wait 15 minutes',
  secrets_unavailable: 'the server has no SECRETS_KEYS',
  on_hold: 'a fraud check holds the withdrawal: the owner resolves the flag first',
};

class Stop extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}
const blocked = (message) => new Stop('SKIP', message);
const failed = (message) => new Stop('FAIL', message);

export class Refused extends Error {}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

export function readConfig(env) {
  if (env.SMOKE_ENV !== 'staging') throw new Refused('set SMOKE_ENV=staging: this test writes data and never runs on production');
  if ((env.APP_ENV ?? '').toLowerCase() === 'production') throw new Refused('APP_ENV=production: not running');
  if (!env.SMOKE_URL) throw new Refused('set SMOKE_URL, for example https://shop.staging.example.com');
  let url;
  try {
    url = new URL(env.SMOKE_URL);
  } catch {
    throw new Refused('SMOKE_URL is not a URL');
  }
  if (url.username || url.password || url.search || url.hash) throw new Refused('SMOKE_URL takes no credentials, query or fragment');
  if (url.protocol !== 'https:' && !(url.protocol === 'http:' && LOOPBACK.has(url.hostname))) {
    throw new Refused('SMOKE_URL must be https (http only on localhost)');
  }
  const amountPaise = Number(env.SMOKE_AMOUNT_PAISE || 50000);
  if (!Number.isSafeInteger(amountPaise) || amountPaise <= 0) throw new Refused('SMOKE_AMOUNT_PAISE must be a whole number of paise');
  const positive = (name, fallback) => {
    const n = Number(env[name] || fallback);
    if (!Number.isFinite(n) || n <= 0) throw new Refused(`${name} must be a number above zero`);
    return n;
  };
  return {
    url,
    host: env.SMOKE_HOST || '',
    ownerEmail: env.SMOKE_OWNER_EMAIL || '',
    ownerPassword: env.SMOKE_OWNER_PASSWORD || '',
    totpSecret: env.SMOKE_OWNER_TOTP_SECRET || '',
    phone: env.SMOKE_PHONE || '',
    logCommand: env.SMOKE_OTP_LOG_COMMAND || '',
    webhookUrl: env.SMOKE_WEBHOOK_URL || '',
    paymentSecret: env.SMOKE_PAYMENT_WEBHOOK_SECRET || '',
    metal: env.SMOKE_METAL || 'gold',
    amountPaise,
    waitMs: positive('SMOKE_WAIT_SECONDS', 60) * 1000,
    pollMs: positive('SMOKE_POLL_MS', 2000),
  };
}

// totp is RFC 6238 as the api uses it: SHA-1, six digits, thirty second steps.
export function totp(base32, atMs = Date.now()) {
  let bits = '';
  for (const c of base32.toUpperCase().replace(/[\s=-]/g, '')) {
    const v = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c);
    if (v < 0) throw blocked('SMOKE_OWNER_TOTP_SECRET is not base32');
    bits += v.toString(2).padStart(5, '0');
  }
  const key = Buffer.from((bits.match(/.{8}/g) ?? []).map((b) => parseInt(b, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(atMs / 30000)));
  const mac = createHmac('sha1', key).update(counter).digest();
  const at = mac[mac.length - 1] & 0x0f;
  return String((mac.readUInt32BE(at) & 0x7fffffff) % 1_000_000).padStart(6, '0');
}

// loggedCodes returns the log lines that carry a code of this purpose for this phone, oldest first. It reads both
// log formats of the worker (JSON and key=value).
export function loggedCodes(text, phone, purpose) {
  const tail = phone.replace(/\D/g, '').slice(-4);
  const found = [];
  for (const line of text.split('\n')) {
    if (!line.includes('otp (log sender')) continue;
    const field = (name) => new RegExp(`(?:"${name}":\\s*"|\\b${name}=)"?([^"\\s,}]+)`).exec(line)?.[1];
    const otp = field('otp');
    if (otp && field('purpose') === purpose && field('phone') === `******${tail}`) found.push({ line: line.trim(), otp });
  }
  return found;
}

function runCommand(command) {
  return new Promise((resolve, reject) => {
    exec(command, { timeout: 20000, maxBuffer: 16 * 1024 * 1024 }, (err, stdout, stderr) => {
      // The command's output may hold codes, so none of it goes into the error.
      if (err) reject(blocked(`SMOKE_OTP_LOG_COMMAND failed (exit ${err.code ?? 'killed'}): run it by hand to see why`));
      else resolve(`${stdout}\n${stderr}`);
    });
  });
}

function request(url, { method, headers, body }) {
  return new Promise((resolve, reject) => {
    const lib = url.protocol === 'https:' ? https : http;
    const options = { method, headers, timeout: 15000 };
    if (url.protocol === 'https:' && headers.Host) options.servername = headers.Host.split(':')[0];
    const req = lib.request(url, options, (res) => {
      let text = '';
      res.setEncoding('utf8');
      res.on('data', (d) => (text += d));
      res.on('end', () => resolve({ status: res.statusCode, text }));
      res.on('error', reject);
    });
    req.on('timeout', () => req.destroy(new Error('no answer in 15 seconds')));
    req.on('error', reject);
    req.end(body);
  });
}

export async function run(env, { out = console.log, ask = askOnTerminal() } = {}) {
  const cfg = readConfig(env);
  let prefix = '';

  async function call(method, path, { token, body, raw, key, extra, api = true } = {}) {
    const headers = { Accept: 'application/json', ...extra };
    if (cfg.host) {
      headers.Host = cfg.host;
      // No proxy in front to say who is calling, and the ledger refuses an entry without an address.
      headers['X-Forwarded-For'] = '127.0.0.1';
    }
    if (token) headers.Authorization = `Bearer ${token}`;
    if (key) headers['Idempotency-Key'] = key;
    const data = raw ?? (body === undefined ? undefined : JSON.stringify(body));
    if (data) {
      headers['Content-Type'] = 'application/json';
      headers['Content-Length'] = Buffer.byteLength(data);
    }
    const base = cfg.url.href.replace(/\/$/, '');
    const res = await request(new URL(base + (api ? prefix : '') + path), { method, headers, body: data });
    let json = {};
    try {
      json = JSON.parse(res.text);
    } catch {
      // Not every answer is JSON (the web pages, the docs).
    }
    return { status: res.status, body: json ?? {}, text: res.text };
  }

  // expect returns the body of an answer with one of the statuses, and otherwise says why the step stops.
  function expect(res, what, ...statuses) {
    if (statuses.includes(res.status)) return res.body;
    const code = res.body.error?.code;
    if (code && Object.hasOwn(BLOCKERS, code)) throw blocked(`${what}: ${BLOCKERS[code]} (${code})`);
    throw failed(`${what}: HTTP ${res.status}${code ? ` ${code}` : ''}`);
  }

  // The guard: only a staging stack serves the API documentation, and nothing but these reads is sent until it is
  // found. The same reads tell whether the proxy serves the api at the root or under /api.
  async function checkTarget() {
    for (const candidate of ['', '/api']) {
      prefix = candidate;
      let spec;
      try {
        spec = await call('GET', '/openapi.yaml');
      } catch (err) {
        throw new Refused(`cannot reach SMOKE_URL: ${err.message}`);
      }
      if (spec.status === 200 && spec.text.startsWith('openapi:')) return;
    }
    throw new Refused(
      'no API documentation at SMOKE_URL (/openapi.yaml), so it is not known to be staging: not running. ' +
        'On staging, check that the proxy sends the api paths to the api.',
    );
  }

  const results = [];
  const done = new Set();
  async function step(name, needs, fn) {
    let status = 'PASS';
    let note;
    const missing = needs.filter((n) => !done.has(n));
    try {
      if (missing.length) throw blocked(`needs "${missing.join('" and "')}" to pass first`);
      note = await fn();
      done.add(name);
    } catch (err) {
      status = err instanceof Stop ? err.status : 'FAIL';
      note = err.message;
    }
    results.push({ name, status, note });
    out(`${status}  ${name}${note ? ` - ${note}` : ''}`);
  }

  // otpFrom runs trigger (the request that sends a code) and returns its answer and the code.
  async function otpFrom(purpose, trigger) {
    const read = async () => loggedCodes(await runCommand(cfg.logCommand), cfg.phone, purpose);
    const before = new Set(cfg.logCommand ? (await read()).map((c) => c.line) : []);
    if (!cfg.logCommand && !ask) throw blocked('cannot read the code: set SMOKE_OTP_LOG_COMMAND or run on a terminal');
    const result = await trigger();
    if (!cfg.logCommand) {
      const otp = (await ask(`Code for ${purpose} (from the worker log): `)).trim();
      if (!otp) throw blocked('no code typed');
      return { result, otp };
    }
    const deadline = Date.now() + cfg.waitMs;
    do {
      const fresh = (await read()).filter((c) => !before.has(c.line));
      if (fresh.length) return { result, otp: fresh.at(-1).otp };
      await sleep(cfg.pollMs);
    } while (Date.now() < deadline);
    throw failed('the code did not show in the worker log: is the worker running with OTP_SENDER=log?');
  }

  // balance is the test customer's holding of the tested metal, in milligrams, as the ledger has it.
  async function balance() {
    const body = expect(await call('GET', '/v1/wallet/balance', { token: customer.token }), 'balance', 200);
    const mg = body[`${cfg.metal}_mg`];
    if (!Number.isSafeInteger(mg)) throw failed(`the balance has no ${cfg.metal}_mg`);
    return mg;
  }

  async function expectBalance(want, when) {
    const got = await balance();
    if (got !== want) throw failed(`balance ${when} is ${got} mg, expected ${want} mg`);
  }

  await checkTarget();
  let owner;
  let customer;
  let order;
  let credited;

  await step('health', [], async () => {
    const tenant = expect(await call('GET', '/v1/tenant'), 'tenant of this domain', 200);
    // With SMOKE_HOST the URL is the api's own port, which has no web pages.
    if (!cfg.host) expect(await call('GET', '/', { api: false }), 'web page', 200);
    const health = await call('GET', '/healthz');
    if (health.status !== 200 || health.body.status !== 'ok') {
      // The proxy does not send /healthz to the api, so the web server answers it. A server error or an answer in
      // the api's shape is the api (or the proxy) in trouble, not a missing route.
      const notRouted = !cfg.host && health.status < 500 && health.body.status === undefined;
      if (!notRouted) throw failed(`health: HTTP ${health.status}`);
      return `shop "${tenant.name}" and web answer; api health and version are not routed by the proxy`;
    }
    const ready = expect(await call('GET', '/readyz'), 'readiness', 200);
    if (ready.status !== 'ready') throw failed(`readiness is ${ready.status}`);
    const version = expect(await call('GET', '/version'), 'version', 200);
    return `version ${version.version} (${version.commit}), shop "${tenant.name}"${cfg.host ? ', web not checked' : ''}`;
  });

  await step('sign in (owner)', [], async () => {
    if (!cfg.ownerEmail || !cfg.ownerPassword) throw blocked('set SMOKE_OWNER_EMAIL and SMOKE_OWNER_PASSWORD');
    let body = expect(
      await call('POST', '/v1/auth/staff/login', { body: { email: cfg.ownerEmail, password: cfg.ownerPassword } }),
      'login', 200,
    );
    if (body.mfa?.status === 'enrollment_required') {
      throw blocked('this account has no two factor set up yet: enrol it once (docs/smoke-test.md)');
    }
    if (body.mfa) {
      let code = '';
      if (cfg.totpSecret) code = totp(cfg.totpSecret);
      else if (ask) code = (await ask('Authenticator code of the owner: ')).trim();
      if (!code) throw blocked('two factor: set SMOKE_OWNER_TOTP_SECRET or run on a terminal');
      body = expect(await call('POST', '/v1/auth/staff/login/totp', { body: { mfa_token: body.mfa.token, code } }), 'two factor', 200);
    }
    owner = body.access_token;
    return `role ${body.subject?.role}`;
  });

  await step('sign in (customer)', [], async () => {
    if (!/^[6-9]\d{9}$/.test(cfg.phone)) throw blocked('set SMOKE_PHONE to a 10 digit test mobile number');
    const { otp } = await otpFrom('login', async () =>
      expect(await call('POST', '/v1/auth/customer/otp/request', { body: { phone: cfg.phone } }), 'code request', 202));
    const body = expect(await call('POST', '/v1/auth/customer/otp/verify', { body: { phone: cfg.phone, otp } }), 'code check', 200);
    customer = { token: body.access_token, uuid: body.subject.uuid };
    return 'code delivered by the worker and accepted';
  });

  await step('quote', ['sign in (customer)'], async () => {
    const res = await call('POST', '/v1/quotes', { token: customer.token, body: { metal: cfg.metal, amount_paise: cfg.amountPaise } });
    if (res.status === 404 && !BLOCKERS[res.body.error?.code]) throw failed('this build of the api has no quote route (HTTP 404)');
    const quote = expect(res, 'quote', 201);
    if (!(quote.quantity_mg > 0 && quote.final_rate_paise_g > 0)) throw failed('the quote has no quantity or rate');
    return `${quote.quantity_mg} mg of ${cfg.metal} for ${quote.amount_paise} paise (${quote.mode})`;
  });

  await step('purchase', ['sign in (customer)'], async () => {
    // The price a shopper is shown. The server only compares it with its own.
    const rates = expect(await call('GET', '/v1/rates'), 'display prices', 200);
    const rate = rates.rates?.find((r) => r.metal === cfg.metal);
    if (!rate?.available) {
      const why = rate?.reason ?? 'not_configured';
      throw blocked(`display prices: ${BLOCKERS[why] ?? 'no price'} (${why})`);
    }
    const key = `smoke-${randomUUID()}`;
    const body = { metal: cfg.metal, amount_paise: cfg.amountPaise, displayed_rate_paise_g: rate.final_rate_paise_g };
    const purchase = expect(await call('POST', '/v1/purchases', { token: customer.token, key, body }), 'purchase', 201);
    if (purchase.checkout_key?.startsWith('rzp_live_')) throw failed('the shop has LIVE gateway keys on staging: replace them with test keys');
    const again = expect(await call('POST', '/v1/purchases', { token: customer.token, key, body }), 'repeat of the purchase', 200);
    if (again.uuid !== purchase.uuid) throw failed('the same Idempotency-Key made a second purchase');
    order = purchase;
    return 'gateway order opened';
  });

  // The gateway's own message that the order was paid, signed as the gateway signs it. No money moves: the payment id is
  // made up, so it is only ever sent to a shop whose gateway keys are test keys.
  await step('payment webhook', ['purchase'], async () => {
    if (!cfg.paymentSecret) throw blocked('set SMOKE_PAYMENT_WEBHOOK_SECRET to the webhook secret of the shop\'s test gateway keys');
    if (!order.checkout_key?.startsWith('rzp_test_')) throw failed('the shop\'s gateway key is not a test key: nothing sent');
    const raw = JSON.stringify({
      event: 'payment.captured',
      payload: {
        payment: {
          entity: {
            id: `pay_smoke_${randomUUID().replaceAll('-', '')}`,
            order_id: order.order_id,
            amount: order.amount_paise,
            currency: 'INR',
            status: 'captured',
          },
        },
      },
    });
    const send = (secret) =>
      call('POST', '/v1/webhooks/payments/razorpay', {
        raw,
        extra: { 'X-Razorpay-Signature': createHmac('sha256', secret).update(raw).digest('hex') },
      });
    const read = async () => expect(await call('GET', `/v1/purchases/${order.uuid}`, { token: customer.token }), 'purchase status', 200);
    const before = await balance();
    const forged = await send(randomUUID());
    if (forged.status !== 401) throw failed(`a wrongly signed message was answered HTTP ${forged.status}, not refused`);
    const answer = await send(cfg.paymentSecret);
    if (answer.status === 401) throw failed('the signed message was refused: is SMOKE_PAYMENT_WEBHOOK_SECRET the shop\'s webhook_secret?');
    expect(answer, 'signed message', 200);
    const paid = await read();
    if (paid.state !== 'paid' || !paid.transaction_uuid) throw failed(`the purchase is ${paid.state} after the payment message`);
    await expectBalance(before + paid.quantity_mg, 'after the payment');
    expect(await send(cfg.paymentSecret), 'repeat of the message', 200);
    if ((await read()).transaction_uuid !== paid.transaction_uuid) throw failed('a repeated message credited again');
    await expectBalance(before + paid.quantity_mg, 'after the repeated message');
    return `${paid.quantity_mg} mg credited once; a wrong signature is refused`;
  });

  await step('counter credit', ['sign in (owner)', 'sign in (customer)'], async () => {
    const key = `smoke-${randomUUID()}`;
    const body = { customer_uuid: customer.uuid, metal: cfg.metal, amount_paise: cfg.amountPaise };
    const create = () => call('POST', '/v1/counter/credits', { token: owner, key, body });
    let id;
    try {
      const before = await balance();
      const { result, otp } = await otpFrom('counter_credit', async () => {
        const made = expect(await create(), 'request', 201);
        id = made.uuid;
        return made;
      });
      const confirmed = expect(await call('POST', `/v1/counter/credits/${result.uuid}/confirm`, { token: owner, body: { otp } }), 'confirm', 200);
      if (confirmed.status !== 'confirmed') throw failed(`status is ${confirmed.status}`);
      const again = expect(await create(), 'repeat of the request', 200);
      if (again.uuid !== result.uuid) throw failed('the same Idempotency-Key made a second request');
      await expectBalance(before + confirmed.quantity_mg, 'after the credit');
      credited = confirmed.quantity_mg;
      return `${credited} mg credited`;
    } catch (err) {
      // A request left pending counts against the daily cash limit. Cancelling a confirmed one is refused.
      if (id) await call('POST', `/v1/counter/credits/${id}/cancel`, { token: owner }).catch(() => {});
      throw err;
    }
  });

  await step('withdrawal', ['counter credit'], async () => {
    // Half of the credit: taking back 80% or more of a fresh buy is held by the fraud check.
    const quantity = Math.max(1, Math.floor(credited / 2));
    const before = await balance();
    const made = expect(
      await call('POST', '/v1/withdrawals', {
        token: customer.token,
        key: `smoke-${randomUUID()}`,
        body: { metal: cfg.metal, quantity_mg: quantity, payout_type: 'cash' },
      }),
      'request', 201,
    );
    const path = `/v1/withdrawals/${made.uuid}`;
    try {
      expect(await call('POST', `${path}/accept`, { token: owner }), 'accept', 200);
      const complete = () => call('POST', `${path}/complete`, { token: owner, body: { otp: made.otp, note: WEBHOOK_DESCRIPTION } });
      const first = expect(await complete(), 'complete', 200);
      if (first.status !== 'completed') throw failed(`status is ${first.status}`);
      const again = expect(await complete(), 'repeat of the completion', 200);
      if (again.transaction_uuid !== first.transaction_uuid) throw failed('a repeated completion debited again');
      await expectBalance(before - quantity, 'after the withdrawal');
      return `${quantity} mg redeemed with the customer's code`;
    } catch (err) {
      await call('POST', `${path}/reject`, { token: owner, body: { reason: WEBHOOK_DESCRIPTION } }).catch(() => {});
      throw err;
    }
  });

  await step('webhook', ['sign in (owner)'], async () => {
    if (!cfg.webhookUrl) throw blocked('set SMOKE_WEBHOOK_URL to a public https receiver that answers 2xx');
    const remove = async (id) => expect(await call('DELETE', `/v1/admin/webhooks/${id}`, { token: owner }), 'delete', 204);
    // Endpoints left by a run that was stopped half way.
    const list = expect(await call('GET', '/v1/admin/webhooks', { token: owner }), 'list', 200);
    for (const e of list.items ?? []) if (e.description === WEBHOOK_DESCRIPTION) await remove(e.uuid);
    const endpoint = expect(
      await call('POST', '/v1/admin/webhooks', {
        token: owner,
        body: { url: cfg.webhookUrl, description: WEBHOOK_DESCRIPTION, event_types: ['fraud.flag.raised'] },
      }),
      'register', 201,
    );
    try {
      const sent = expect(await call('POST', `/v1/admin/webhooks/${endpoint.uuid}/test`, { token: owner }), 'test send', 202);
      const deadline = Date.now() + cfg.waitMs;
      let delivery;
      do {
        const log = expect(await call('GET', `/v1/admin/webhook-deliveries?endpoint=${endpoint.uuid}`, { token: owner }), 'delivery log', 200);
        delivery = (log.items ?? []).find((d) => d.uuid === sent.delivery_uuid);
        if (delivery?.status === 'delivered') return `test delivery answered ${delivery.last_status_code}`;
        if (delivery?.status === 'failed' || delivery?.last_error) break;
        await sleep(cfg.pollMs);
      } while (Date.now() < deadline);
      throw failed(`not delivered: ${delivery?.last_error ?? 'still waiting, is the worker running?'}`);
    } finally {
      await remove(endpoint.uuid);
    }
  });

  const count = (s) => results.filter((r) => r.status === s).length;
  out(`\n${count('PASS')} passed, ${count('FAIL')} failed, ${count('SKIP')} could not run`);
  const code = count('FAIL') ? EXIT.failed : count('SKIP') ? EXIT.incomplete : EXIT.passed;
  return { code, results };
}

function askOnTerminal() {
  if (!process.stdin.isTTY) return null;
  return async (question) => {
    const rl = createInterface({ input: process.stdin, output: process.stderr });
    try {
      return await rl.question(question);
    } finally {
      rl.close();
    }
  };
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    process.exitCode = (await run(process.env)).code;
  } catch (err) {
    console.error(err instanceof Refused ? `refused: ${err.message}` : `error: ${err.message}`);
    process.exitCode = EXIT.refused;
  }
}
