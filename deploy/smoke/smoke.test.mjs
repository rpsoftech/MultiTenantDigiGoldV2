// node --test deploy/smoke/smoke.test.mjs
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHmac } from 'node:crypto';
import { appendFileSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';

import { EXIT, Refused, loggedCodes, readConfig, run, totp } from './smoke.mjs';

const PHONE = '9876500042';
const PASSWORD = 'owner-password-not-to-print';
// The published RFC 6238 test value, in parts so that it is not taken for a real secret.
const TOTP_SECRET = ['GEZD', 'GNBV', 'GY3T', 'QOJQ'].join('').repeat(2);
const OWNER_TOKEN = 'dga_owner-token-not-to-print';
const CUSTOMER_TOKEN = 'dga_customer-token-not-to-print';
const WITHDRAWAL_OTP = '770011';
const HOOK_SECRET = 'whsec_not-to-print';
const PAYMENT_SECRET = 'payment-webhook-secret-not-to-print';

const dir = mkdtempSync(join(tmpdir(), 'smoke-'));
after(() => rmSync(dir, { recursive: true, force: true }));
const cat = join(dir, 'cat.mjs');
writeFileSync(cat, "import { readFileSync } from 'node:fs';\nprocess.stdout.write(readFileSync(process.argv[2], 'utf8'));\n");

let worlds = 0;

// world is a small stand-in for a staging stack. overrides replaces the answer of "METHOD path".
async function world(t, overrides = {}) {
  const logFile = join(dir, `worker-${worlds++}.log`);
  writeFileSync(logFile, '');
  const w = { prefix: '', requests: [], codes: [], endpoints: [], logFile, seq: 0, balance: 0, purchases: new Map(), paid: [] };
  const logCode = (purpose) => {
    const otp = String(100000 + ++w.seq);
    w.codes.push(otp);
    appendFileSync(logFile, `worker-1  | {"time":"${w.seq}","msg":"otp (log sender, not for production)","phone":"******${PHONE.slice(-4)}","purpose":"${purpose}","otp":"${otp}"}\n`);
    w.last = { ...w.last, [purpose]: otp };
  };
  const keys = new Map();
  const once = (key, make) => (keys.has(key) ? [200, keys.get(key)] : [201, keys.set(key, make()).get(key)]);
  const error = (status, code) => [status, { error: { code, message: code } }];

  const routes = {
    'GET /healthz': () => [200, { status: 'ok' }],
    'GET /readyz': () => [200, { status: 'ready' }],
    'GET /version': () => [200, { version: 'sha-test', commit: 'abc' }],
    'GET /openapi.yaml': () => [200, 'openapi: 3.0.3\n'],
    'GET /': () => [200, '<html></html>'],
    'GET /v1/tenant': () => [200, { uuid: 't', name: 'Shop', status: 'active' }],
    'POST /v1/auth/staff/login': ({ body }) =>
      body.password === PASSWORD ? [200, { mfa: { status: 'required', token: 'mfa' } }] : error(401, 'invalid_credentials'),
    'POST /v1/auth/staff/login/totp': ({ body }) =>
      body.code === totp(TOTP_SECRET) ? [200, { access_token: OWNER_TOKEN, subject: { role: 'owner' } }] : error(401, 'invalid_code'),
    'POST /v1/auth/customer/otp/request': () => (logCode('login'), [202, {}]),
    'POST /v1/auth/customer/otp/verify': ({ body }) =>
      body.otp === w.last.login ? [200, { access_token: CUSTOMER_TOKEN, subject: { uuid: 'cust' } }] : error(401, 'invalid_otp'),
    'GET /v1/rates': () => [200, { rates: [{ metal: 'gold', available: true, final_rate_paise_g: 700000 }] }],
    'POST /v1/quotes': () => [201, { quantity_mg: 70, final_rate_paise_g: 700000, amount_paise: 50000, mode: 'dynamic' }],
    'POST /v1/purchases': ({ key }) =>
      once(key, () => {
        const p = { uuid: `p-${++w.seq}`, order_id: `order_${w.seq}`, amount_paise: 50000, quantity_mg: 70, state: 'created', checkout_key: 'rzp_test_key' };
        w.purchases.set(p.uuid, p);
        return p;
      }),
    'GET /v1/purchases/:id': ({ id }) => [200, w.purchases.get(id)],
    'POST /v1/webhooks/payments/razorpay': ({ text, headers }) => {
      if (headers['x-razorpay-signature'] !== createHmac('sha256', PAYMENT_SECRET).update(text).digest('hex')) return error(401, 'invalid_webhook');
      const pay = JSON.parse(text).payload.payment.entity;
      const p = [...w.purchases.values()].find((x) => x.order_id === pay.order_id);
      if (p && p.state !== 'paid' && pay.amount === p.amount_paise && pay.currency === 'INR') {
        Object.assign(p, { state: 'paid', transaction_uuid: `tx-${p.uuid}` });
        w.balance += p.quantity_mg;
        w.paid.push(pay.id);
      } else if (p && w.onRepeat) w.onRepeat(p);
      return [200, { status: 'applied' }];
    },
    'GET /v1/wallet/balance': () => [200, { gold_mg: w.balance, silver_mg: 0 }],
    'POST /v1/counter/credits': ({ key }) => once(key, () => (logCode('counter_credit'), { uuid: 'cc', status: 'pending' })),
    'POST /v1/counter/credits/cc/confirm': ({ body }) =>
      body.otp === w.last.counter_credit ? ((w.balance += 70), [200, { uuid: 'cc', status: 'confirmed', quantity_mg: 70 }]) : error(422, 'invalid_otp'),
    'POST /v1/counter/credits/cc/cancel': () => [200, {}],
    'POST /v1/withdrawals': ({ body }) => {
      w.withdrawing = body.quantity_mg;
      return body.quantity_mg < 0.8 * 70 ? [201, { uuid: 'wd', otp: WITHDRAWAL_OTP }] : error(409, 'on_hold');
    },
    'POST /v1/withdrawals/wd/accept': () => [200, {}],
    'POST /v1/withdrawals/wd/complete': () => {
      w.balance -= w.withdrawing;
      w.withdrawing = 0;
      return [200, { status: 'completed', transaction_uuid: 'tx' }];
    },
    'POST /v1/withdrawals/wd/reject': () => [200, {}],
    'GET /v1/admin/webhooks': () => [200, { items: w.endpoints }],
    'POST /v1/admin/webhooks': ({ body }) => {
      w.endpoints.push({ uuid: `e${++w.seq}`, description: body.description });
      return [201, { ...w.endpoints.at(-1), secret: HOOK_SECRET }];
    },
    'POST /v1/admin/webhooks/:id/test': () => [202, { delivery_uuid: 'dl' }],
    'DELETE /v1/admin/webhooks/:id': ({ id }) => ((w.endpoints = w.endpoints.filter((e) => e.uuid !== id)), [204, '']),
    'GET /v1/admin/webhook-deliveries': () => [200, { items: [{ uuid: 'dl', status: 'delivered', last_status_code: 204 }] }],
    ...overrides,
  };

  const server = http.createServer((req, res) => {
    let text = '';
    req.on('data', (d) => (text += d));
    req.on('end', () => {
      const full = req.url.split('?')[0];
      const path = full.startsWith(w.prefix) ? full.slice(w.prefix.length) : '/not-the-api';
      const id = /^\/v1\/(?:admin\/webhooks|purchases)\/([^/]+)/.exec(path)?.[1];
      const name = `${req.method} ${id ? path.replace(id, ':id') : path}`;
      w.requests.push({ name, auth: req.headers.authorization, host: req.headers.host, from: req.headers['x-forwarded-for'], text });
      const route = routes[name];
      const [status, body] = route
        ? route({ body: text ? JSON.parse(text) : {}, text, headers: req.headers, key: req.headers['idempotency-key'], id })
        : [404, {}];
      res.statusCode = status;
      res.end(typeof body === 'string' ? body : JSON.stringify(body));
    });
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => server.close());

  w.env = {
    SMOKE_ENV: 'staging',
    SMOKE_URL: `http://127.0.0.1:${server.address().port}`,
    SMOKE_OWNER_EMAIL: 'owner@example.com',
    SMOKE_OWNER_PASSWORD: PASSWORD,
    SMOKE_OWNER_TOTP_SECRET: TOTP_SECRET,
    SMOKE_PHONE: PHONE,
    SMOKE_OTP_LOG_COMMAND: `"${process.execPath}" "${cat}" "${logFile}"`,
    SMOKE_WEBHOOK_URL: 'https://hooks.example.com/smoke',
    SMOKE_PAYMENT_WEBHOOK_SECRET: PAYMENT_SECRET,
    SMOKE_WAIT_SECONDS: '2',
    SMOKE_POLL_MS: '10',
  };
  return w;
}

async function smoke(w, env = {}) {
  const lines = [];
  const { code, results } = await run({ ...w.env, ...env }, { out: (l) => lines.push(l), ask: null });
  const status = Object.fromEntries(results.map((r) => [r.name, r.status]));
  return { code, status, results, output: lines.join('\n'), note: (n) => results.find((r) => r.name === n).note };
}

const STEPS = ['health', 'sign in (owner)', 'sign in (customer)', 'quote', 'purchase', 'payment webhook', 'counter credit', 'withdrawal', 'webhook'];
const called = (w, name) => w.requests.filter((r) => r.name === name).length;

function assertNoSecrets(w, output) {
  for (const secret of [PASSWORD, TOTP_SECRET, OWNER_TOKEN, CUSTOMER_TOKEN, WITHDRAWAL_OTP, HOOK_SECRET, PAYMENT_SECRET, PHONE, ...w.codes]) {
    assert.ok(!output.includes(secret), `the output holds a secret: ${secret}`);
  }
}

test('every step passes, twice, and no secret is printed', async (t) => {
  const w = await world(t);
  // Through the proxy the caller's address is the proxy's to say.
  t.after(() => assert.ok(w.requests.every((q) => q.from === undefined)));
  for (let i = 0; i < 2; i++) {
    const r = await smoke(w);
    assert.equal(r.code, EXIT.passed, r.output);
    assert.deepEqual(r.results.map((x) => [x.name, x.status]), STEPS.map((s) => [s, 'PASS']));
    assertNoSecrets(w, r.output);
    assert.equal(w.endpoints.length, 0, 'the webhook endpoint was left behind');
  }
  assert.equal(called(w, 'POST /v1/counter/credits/cc/cancel'), 0);
});

test('a leftover webhook endpoint of an earlier run is removed, others are kept', async (t) => {
  const w = await world(t);
  w.endpoints.push({ uuid: 'old', description: 'smoke test' }, { uuid: 'erp', description: 'ERP' });
  assert.equal((await smoke(w)).code, EXIT.passed);
  assert.deepEqual(w.endpoints.map((e) => e.uuid), ['erp']);
});

test('missing keys and settings are reported as could not run', async (t) => {
  const w = await world(t, { 'POST /v1/purchases': () => [422, { error: { code: 'payment_not_configured' } }] });
  const r = await smoke(w, { SMOKE_WEBHOOK_URL: '' });
  assert.equal(r.code, EXIT.incomplete, r.output);
  assert.equal(r.status.purchase, 'SKIP');
  assert.match(r.note('purchase'), /no payment gateway keys/);
  assert.equal(r.status.webhook, 'SKIP');
  assert.match(r.note('webhook'), /SMOKE_WEBHOOK_URL/);
  assert.equal(r.status.withdrawal, 'PASS');
});

test('a closed market blocks the quote and the purchase', async (t) => {
  const closed = () => [503, { error: { code: 'market_closed' } }];
  const w = await world(t, {
    'POST /v1/quotes': closed,
    'POST /v1/counter/credits': closed,
    'GET /v1/rates': () => [200, { rates: [{ metal: 'gold', available: false, reason: 'market_closed' }] }],
  });
  const r = await smoke(w);
  assert.equal(r.code, EXIT.incomplete, r.output);
  assert.deepEqual([r.status.quote, r.status.purchase, r.status['counter credit'], r.status.withdrawal], ['SKIP', 'SKIP', 'SKIP', 'SKIP']);
  assert.equal(called(w, 'POST /v1/purchases'), 0);
});

test('without test accounts the dependent steps say why', async (t) => {
  const w = await world(t);
  const r = await smoke(w, { SMOKE_OWNER_PASSWORD: '', SMOKE_PHONE: '' });
  assert.equal(r.code, EXIT.incomplete);
  assert.match(r.note('counter credit'), /needs "sign in \(owner\)" and "sign in \(customer\)"/);
});

test('a missing quote route fails the quote and the other steps still run', async (t) => {
  const w = await world(t, { 'POST /v1/quotes': () => [404, { error: { code: 'http_error' } }] });
  const r = await smoke(w);
  assert.equal(r.code, EXIT.failed);
  assert.match(r.note('quote'), /no quote route/);
  assert.deepEqual([r.status.purchase, r.status.withdrawal, r.status.webhook], ['PASS', 'PASS', 'PASS']);
});

test('live gateway keys fail the purchase', async (t) => {
  const w = await world(t, { 'POST /v1/purchases': () => [201, { uuid: 'p', checkout_key: 'rzp_live_x' }] });
  const r = await smoke(w);
  assert.equal(r.code, EXIT.failed);
  assert.match(r.note('purchase'), /LIVE/);
});

test('the payment message is signed, refused when forged, and only sent for a test key', async (t) => {
  const w = await world(t);
  assert.equal((await smoke(w)).status['payment webhook'], 'PASS');
  assert.equal(called(w, 'POST /v1/webhooks/payments/razorpay'), 3);
  assert.match(w.paid[0], /^pay_smoke_[0-9a-f]{32}$/);

  const none = await smoke(w, { SMOKE_PAYMENT_WEBHOOK_SECRET: '' });
  assert.equal(none.status['payment webhook'], 'SKIP');
  assert.equal(none.code, EXIT.incomplete);
  assert.equal(called(w, 'POST /v1/webhooks/payments/razorpay'), 3);

  for (const checkout_key of ['rzp_live_x', 'key_of_unknown_kind', undefined]) {
    let asked = 0;
    const other = await world(t, {
      'POST /v1/purchases': () => [asked++ ? 200 : 201, { uuid: 'p', order_id: 'o', checkout_key }],
    });
    const r = await smoke(other);
    // Live keys already fail the purchase. Any other key that is not a test key stops here.
    const live = checkout_key === 'rzp_live_x';
    assert.deepEqual([r.status.purchase, r.status['payment webhook']], live ? ['FAIL', 'SKIP'] : ['PASS', 'FAIL'], `${checkout_key}`);
    assert.equal(called(other, 'POST /v1/webhooks/payments/razorpay'), 0, `${checkout_key}`);
  }
});

test('a shop that accepts a forged payment message fails', async (t) => {
  const w = await world(t, { 'POST /v1/webhooks/payments/razorpay': () => [200, { status: 'applied' }] });
  const r = await smoke(w);
  assert.equal(r.status['payment webhook'], 'FAIL');
  assert.match(r.note('payment webhook'), /wrongly signed/);
  assert.equal(called(w, 'POST /v1/webhooks/payments/razorpay'), 1);
});

test('a wrong webhook secret fails and says which setting', async (t) => {
  const w = await world(t);
  const r = await smoke(w, { SMOKE_PAYMENT_WEBHOOK_SECRET: 'another' });
  assert.equal(r.status['payment webhook'], 'FAIL');
  assert.match(r.note('payment webhook'), /SMOKE_PAYMENT_WEBHOOK_SECRET/);
});

test('a payment message that does not mark the order paid fails', async (t) => {
  let n = 0;
  const w = await world(t, {
    'POST /v1/webhooks/payments/razorpay': () => (++n === 1 ? [401, {}] : [200, { status: 'ignored' }]),
  });
  const r = await smoke(w);
  assert.equal(r.status['payment webhook'], 'FAIL');
  assert.match(r.note('payment webhook'), /is created after/);
});

test('a repeated payment message that credits again fails', async (t) => {
  const again = [
    [(w) => (p) => (w.balance += p.quantity_mg), /after the repeated message/],
    [() => (p) => (p.transaction_uuid = 'tx-second'), /credited again/],
  ];
  for (const [onRepeat, note] of again) {
    const w = await world(t);
    w.onRepeat = onRepeat(w);
    const r = await smoke(w);
    assert.equal(r.status['payment webhook'], 'FAIL', r.output);
    assert.match(r.note('payment webhook'), note);
  }
});

test('a balance that does not move with the money fails the step that moved it', async (t) => {
  // Each stub answers the balance from what the run did so far, wrong by one movement.
  const cases = [
    ['payment webhook', (w) => w.balance - (w.paid.length ? 70 : 0), /after the payment/],
    ['counter credit', (w) => Math.min(w.balance, 70), /after the credit/],
    ['withdrawal', (w) => w.balance + (w.withdrawing === 0 ? 35 : 0), /after the withdrawal/],
  ];
  for (const [step, answer, note] of cases) {
    let w;
    w = await world(t, { 'GET /v1/wallet/balance': () => [200, { gold_mg: answer(w), silver_mg: 0 }] });
    const r = await smoke(w);
    assert.equal(r.status[step], 'FAIL', `${step}: ${r.output}`);
    assert.match(r.note(step), note);
  }
});

test('a failed confirm cancels the pending counter credit', async (t) => {
  const w = await world(t, { 'POST /v1/counter/credits/cc/confirm': () => [500, { error: { code: 'internal' } }] });
  const r = await smoke(w);
  assert.equal(r.code, EXIT.failed);
  assert.equal(r.status['counter credit'], 'FAIL');
  assert.equal(r.status.withdrawal, 'SKIP');
  assert.equal(called(w, 'POST /v1/counter/credits/cc/cancel'), 1);
});

test('a failed completion rejects the withdrawal', async (t) => {
  const w = await world(t, { 'POST /v1/withdrawals/wd/complete': () => [500, {}] });
  const r = await smoke(w);
  assert.equal(r.status.withdrawal, 'FAIL');
  assert.equal(called(w, 'POST /v1/withdrawals/wd/reject'), 1);
});

test('a webhook that is not delivered fails and is still removed', async (t) => {
  const w = await world(t, {
    'GET /v1/admin/webhook-deliveries': () => [200, { items: [{ uuid: 'dl', status: 'pending', last_error: 'connect' }] }],
  });
  const r = await smoke(w);
  assert.equal(r.status.webhook, 'FAIL');
  assert.match(r.note('webhook'), /connect/);
  assert.equal(w.endpoints.length, 0);
});

test('a code that never reaches the log fails the sign in', async (t) => {
  const w = await world(t, { 'POST /v1/auth/customer/otp/request': () => [202, {}] });
  const r = await smoke(w, { SMOKE_WAIT_SECONDS: '0.1' });
  assert.equal(r.status['sign in (customer)'], 'FAIL');
  assert.match(r.note('sign in (customer)'), /worker/);
});

test('a failing log command keeps its output to itself', async (t) => {
  const w = await world(t);
  const r = await smoke(w, { SMOKE_OTP_LOG_COMMAND: `"${process.execPath}" "${cat}" "${join(dir, 'no-such-file')}"` });
  assert.equal(r.status['sign in (customer)'], 'SKIP');
  assert.doesNotMatch(r.output, /no-such-file|ENOENT/);
});

test('SMOKE_HOST names the shop when the api port is called directly', async (t) => {
  const w = await world(t);
  const r = await smoke(w, { SMOKE_HOST: 'shop.example.com' });
  assert.equal(r.code, EXIT.passed, r.output);
  assert.ok(w.requests.every((q) => q.host === 'shop.example.com'));
  assert.ok(w.requests.every((q) => q.from === '127.0.0.1'));
  assert.equal(called(w, 'GET /'), 0);
});

test('the api under /api is found', async (t) => {
  const w = await world(t);
  w.prefix = '/api';
  const r = await smoke(w, { SMOKE_HOST: 'shop.example.com' });
  assert.equal(r.code, EXIT.passed, r.output);
});

test('a proxy that does not route the health checks still passes health on the shop and web', async (t) => {
  const w = await world(t, { 'GET /healthz': () => [200, '<html></html>'] });
  const r = await smoke(w);
  assert.equal(r.status.health, 'PASS', r.output);
  assert.match(r.note('health'), /not routed by the proxy/);
});

test('a failing health check fails health through the proxy too', async (t) => {
  const answers = [
    [500, { error: { code: 'internal' } }],
    [503, { status: 'not_ready' }],
    [502, '<html>bad gateway</html>'],
    [200, { status: 'degraded' }],
  ];
  for (const answer of answers) {
    const w = await world(t, { 'GET /healthz': () => answer });
    const r = await smoke(w);
    assert.equal(r.status.health, 'FAIL', `${answer[0]}: ${r.output}`);
    assert.equal(r.code, EXIT.failed);
  }
});

test('a web answer of not found for /healthz is an unrouted path', async (t) => {
  const w = await world(t, { 'GET /healthz': () => [404, '<html></html>'] });
  assert.equal((await smoke(w)).status.health, 'PASS');
});

test('waiting times must be numbers above zero', () => {
  const env = { SMOKE_ENV: 'staging', SMOKE_URL: 'https://shop.example.com' };
  for (const name of ['SMOKE_WAIT_SECONDS', 'SMOKE_POLL_MS']) {
    for (const value of ['soon', '0', '-1', 'Infinity']) {
      assert.throws(() => readConfig({ ...env, [name]: value }), Refused, `${name}=${value}`);
    }
  }
});

test('a stack without the api docs is refused before anything is sent', async (t) => {
  const w = await world(t, { 'GET /openapi.yaml': () => [404, {}] });
  await assert.rejects(smoke(w), Refused);
  assert.deepEqual(w.requests.filter((r) => !r.name.startsWith('GET ') || r.auth || r.text), []);
});

test('production is refused from the settings, without a request', async (t) => {
  const w = await world(t);
  for (const env of [{ SMOKE_ENV: '' }, { SMOKE_ENV: 'production' }, { APP_ENV: 'Production' }]) {
    await assert.rejects(smoke(w, env), Refused);
  }
  assert.equal(w.requests.length, 0);
});

test('the address must be https, or localhost, and carry no credentials', () => {
  const read = (SMOKE_URL) => readConfig({ SMOKE_ENV: 'staging', SMOKE_URL });
  for (const url of ['http://shop.example.com', 'https://user:pw@shop.example.com', 'https://shop.example.com/?a=1', 'shop', '']) {
    assert.throws(() => read(url), Refused, url);
  }
  for (const url of ['https://shop.example.com', 'http://127.0.0.1:8080', 'http://localhost:8080']) read(url);
});

test('the command line exits with the refused code', () => {
  const r = spawnSync(process.execPath, [fileURLToPath(new URL('./smoke.mjs', import.meta.url))], { env: {}, encoding: 'utf8' });
  assert.equal(r.status, EXIT.refused);
  assert.match(r.stderr, /refused: set SMOKE_ENV=staging/);
});

test('totp matches the published test value', () => {
  assert.equal(totp(TOTP_SECRET, 59_000), '287082');
});

test('codes are read from both log formats, for the right phone and purpose', () => {
  const text = [
    'time=x level=INFO msg="otp (log sender, not for production)" phone=******0042 purpose=login otp=111111',
    '{"msg":"otp (log sender, not for production)","phone":"******0042","purpose":"login","otp":"222222"}',
    '{"msg":"otp (log sender, not for production)","phone":"******0042","purpose":"counter_credit","otp":"333333"}',
    '{"msg":"otp (log sender, not for production)","phone":"******9999","purpose":"login","otp":"444444"}',
  ].join('\n');
  assert.deepEqual(loggedCodes(text, PHONE, 'login').map((c) => c.otp), ['111111', '222222']);
});
