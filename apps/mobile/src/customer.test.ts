// @vitest-environment jsdom
import { sampleConfig } from '@digigold/config-schema';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { Api } from './api';
import { App } from './app';
import { handleBack } from './back';
import { CheckoutRequest, CheckoutResult } from './checkout';
import { fakeApi, memoryStore, TENANT } from './testing';

// Not the example shown in the error text, which is on screen on purpose.
const PAN = 'QWXYZ9876K';
type Routes = Parameters<typeof fakeApi>[0];

function signedInStore() {
  const store = memoryStore();
  store.data.set(`session:${TENANT}`, JSON.stringify({ access: 'a', refresh: 'r', subject: 'c1' }));
  return store;
}

function start(routes: Routes, open: (r: CheckoutRequest) => Promise<CheckoutResult> = async () => ({ paid: false }), store = signedInStore()) {
  const server = fakeApi(routes);
  const root = document.createElement('main');
  document.body.replaceChildren(root);
  const api = new Api({ apiOrigin: 'https://shop.test', tenantId: TENANT, fetch: server.fetch, store });
  const app = new App(root, api, { razorpay: { open: vi.fn(open) } });
  app.show({ kind: 'ready', config: sampleConfig('Demo Jewellers') });
  return { app, root, server, store };
}

const text = (root: HTMLElement) => root.textContent ?? '';
const find = (root: HTMLElement, label: string) =>
  [...root.querySelectorAll('button')].find((b) => b.textContent === label && !b.hidden);
async function tap(root: HTMLElement, label: string) {
  await vi.waitFor(() => expect(find(root, label)?.disabled).toBe(false));
  find(root, label)!.click();
}
const sees = (root: HTMLElement, expected: string) => vi.waitFor(() => expect(text(root)).toContain(expected));
const gone = (root: HTMLElement, unexpected: string) => vi.waitFor(() => expect(text(root)).not.toContain(unexpected));
const input = (root: HTMLElement, name: string) => root.querySelector<HTMLInputElement>(`[name="${name}"]`)!;
async function type(root: HTMLElement, name: string, value: string) {
  await vi.waitFor(() => expect(input(root, name)).not.toBeNull());
  input(root, name).value = value;
}
const submit = (root: HTMLElement, name: string) => input(root, name).closest('form')!.requestSubmit();
const settle = () => new Promise((resolve) => setTimeout(resolve, 20));
const keysOf = (server: ReturnType<typeof fakeApi>, path: string) => server.sent('POST', path).map((c) => c.headers['idempotency-key']);

const none: [number, unknown] = [200, { tier: 'none' }];
const full: [number, unknown] = [200, { tier: 'full', pan_masked: 'XXXXXX234F' }];
const terms: [number, unknown] = [200, { version: '2026-12', body_url: 'https://shop.test/terms' }];
const attempt = (status: string, failure_code?: string) => ({
  uuid: 'k1', status, pan_masked: 'XXXXXX234F', failure_code, created_at: '2026-01-02T03:04:05Z',
});

async function enterPan(root: HTMLElement) {
  await type(root, 'pan', PAN.toLowerCase());
  input(root, 'consent').checked = true;
  submit(root, 'pan');
}

beforeEach(() => void vi.spyOn(console, 'error').mockImplementation(() => undefined));

describe('KYC', () => {
  const quote = {
    uuid: 'q1', metal: 'gold', final_rate_paise_g: 700000, gst_paise_g: 20000, amount_paise: 9000000, quantity_mg: 12857,
    created_at: '2026-01-01T10:00:00Z', expires_at: '2026-01-01T10:02:30Z', expired: false,
  };
  const order = {
    uuid: 'p1', state: 'awaiting_payment', metal: 'gold', amount_paise: 9000000, quantity_mg: 12857, rate_paise_g: 700000,
    created_at: '2026-01-01T10:00:00Z', lock_expires_at: '2026-01-01T10:02:30Z', provider: 'razorpay', order_id: 'order_1',
    checkout_key: 'rzp_test_key',
  };

  it('lets a purchase over the limit go on once the check has passed', async () => {
    const { root, server } = start(
      {
        'GET /v1/rates': [[200, { rates: [] }]],
        'POST /v1/quotes': [[422, { error: { code: 'kyc_required' } }], [201, quote]],
        'GET /v1/kyc': [none, full],
        'GET /v1/kyc/terms': [terms],
        'POST /v1/kyc/verifications': [[201, attempt('verified')]],
        'POST /v1/purchases': [[201, order]],
        'POST /v1/purchases/p1/confirm': [[200, { ...order, state: 'paid' }]],
        'GET /v1/wallet/balance': [[200, { gold_mg: 12857, silver_mg: 0 }]],
      },
      async () => ({ paid: true, paymentId: 'pay_1', signature: 'sig' }),
    );
    await tap(root, 'Buy');
    await type(root, 'amount', '90000');
    submit(root, 'amount');
    await sees(root, 'identity check (KYC) is needed');
    await tap(root, 'Do the identity check (KYC)');
    await enterPan(root);
    await sees(root, 'KYC is complete.');
    expect(server.sent('POST', '/v1/kyc/verifications')[0]!.body).toEqual({ pan: PAN, terms_version: '2026-12', consent: true });
    await tap(root, 'Continue to buy');
    await type(root, 'amount', '90000');
    expect(text(root)).not.toContain('identity check (KYC) is needed');
    submit(root, 'amount');
    await tap(root, 'Confirm and pay');
    await sees(root, 'Payment received.');
  });

  it('keeps the PAN nowhere: not on the phone, not in a log, not in the box', async () => {
    const logs = (['log', 'info', 'warn', 'error', 'debug'] as const).map((level) =>
      vi.spyOn(console, level).mockImplementation(() => undefined),
    );
    const { root, server, store } = start({
      'GET /v1/kyc': [none],
      'GET /v1/kyc/terms': [terms],
      'POST /v1/kyc/verifications': [null, [500, {}], [400, { error: { code: 'bad_request' } }]],
    });
    let release = () => undefined as void;
    server.hold = (path) => (path === '/v1/kyc/verifications' ? new Promise((resolve) => (release = resolve)) : undefined);
    await tap(root, 'KYC');
    await enterPan(root);
    await vi.waitFor(() => expect(server.sent('POST', '/v1/kyc/verifications')).toHaveLength(1));
    // Emptied before the answer is known.
    expect(input(root, 'pan').value).toBe('');
    server.hold = undefined;
    release();
    await sees(root, 'No answer from the shop');
    for (const expected of ['Something went wrong', 'Enter a valid PAN']) {
      await vi.waitFor(() => expect(find(root, 'Verify')!.disabled).toBe(false));
      await enterPan(root);
      await sees(root, expected);
    }
    const everything = JSON.stringify([[...store.data], logs.map((l) => l.mock.calls), root.innerHTML]).toUpperCase();
    expect(everything).not.toContain(PAN);
    // The same request while the answer is unknown, and the key holds nothing of the PAN.
    const keys = keysOf(server, '/v1/kyc/verifications');
    expect(new Set(keys).size).toBe(1);
    expect(keys[0]).not.toContain(PAN);
  });

  it('takes a new key after a definite answer', async () => {
    const { root, server } = start({
      'GET /v1/kyc': [none],
      'GET /v1/kyc/terms': [terms],
      'POST /v1/kyc/verifications': [[409, { error: { code: 'in_progress' } }]],
    });
    await tap(root, 'KYC');
    for (const count of [1, 2]) {
      await vi.waitFor(() => expect(find(root, 'Verify')!.disabled).toBe(false));
      await enterPan(root);
      await vi.waitFor(() => expect(server.sent('POST', '/v1/kyc/verifications')).toHaveLength(count));
      await sees(root, 'A check is already running.');
      await settle();
    }
    const keys = keysOf(server, '/v1/kyc/verifications');
    expect(keys[1]).not.toBe(keys[0]);
  });

  it('says to try again tomorrow after too many refused checks', async () => {
    const { root } = start({
      'GET /v1/kyc': [none],
      'GET /v1/kyc/terms': [terms],
      'POST /v1/kyc/verifications': [[429, { error: { code: 'too_many_attempts' } }]],
    });
    await tap(root, 'KYC');
    await enterPan(root);
    await sees(root, 'Too many unsuccessful checks. Try again tomorrow.');
  });

  it('sends nothing without a valid PAN and consent', async () => {
    const { root, server } = start({ 'GET /v1/kyc': [none], 'GET /v1/kyc/terms': [terms] });
    await tap(root, 'KYC');
    await type(root, 'pan', 'ABC');
    submit(root, 'pan');
    await sees(root, 'Enter a valid PAN');
    await vi.waitFor(() => expect(find(root, 'Verify')!.disabled).toBe(false));
    await type(root, 'pan', PAN);
    submit(root, 'pan');
    await sees(root, 'Agree to the terms');
    expect(server.sent('POST', '/v1/kyc/verifications')).toHaveLength(0);
  });

  it.each([
    ['name_mismatch', 'The name on this PAN is not the name in your profile.'],
    ['profile_incomplete', 'Add your name in your profile first, then check your PAN.'],
    ['invalid_pan', 'This PAN could not be verified.'],
    ['something_new', 'Your identity could not be verified.'],
  ])('explains a check that failed with %s', async (code, shown) => {
    const { root } = start({ 'GET /v1/kyc': [[200, { tier: 'none', latest: attempt('rejected', code) }]], 'GET /v1/kyc/terms': [terms] });
    await tap(root, 'KYC');
    await sees(root, shown);
    expect(text(root)).not.toContain(code);
  });

  it('sends a customer with no name to the profile', async () => {
    const { root } = start({
      'GET /v1/kyc': [none],
      'GET /v1/kyc/terms': [terms],
      'POST /v1/kyc/verifications': [[409, { error: { code: 'profile_incomplete' } }]],
      'GET /v1/profile': [[200, { first_name: '', last_name: '', address: '', email: '' }]],
    });
    await tap(root, 'KYC');
    await enterPan(root);
    await sees(root, 'Add your name in your profile first');
    await tap(root, 'Open my profile');
    await sees(root, 'printed on your invoices');
  });

  it.each([
    ['no identity provider', [404, { error: { code: 'http_error' } }], 'KYC is not available at this shop yet.'],
    ['no terms', none, 'The terms are not published yet'],
  ] as const)('says when there is %s', async (_, status, shown) => {
    const { root } = start({
      'GET /v1/kyc': [status as [number, unknown]],
      'GET /v1/kyc/terms': [[404, { error: { code: 'no_terms' } }]],
    });
    await tap(root, 'KYC');
    await sees(root, shown);
  });
});

describe('a payment the app was closed in the middle of', () => {
  const made = new Date(Date.now() - 3 * 60_000).toISOString();
  const pending = { uuid: 'p9', state: 'awaiting_payment', metal: 'gold', amount_paise: 500000, quantity_mg: 700, created_at: made };

  it('is found on the next start with the state the server gives', async () => {
    const { root, server } = start({
      'GET /v1/purchases': [[200, { items: [pending] }]],
      'GET /v1/purchases/p9': [[200, { ...pending, state: 'paid' }]],
    });
    await sees(root, 'Waiting for payment');
    expect(text(root)).toContain('do not pay again');
    await tap(root, 'Check payment status');
    await sees(root, 'Paid');
    await gone(root, 'Waiting for payment');
    // Looking is all the app does: it never pays or buys again by itself.
    expect(server.calls.filter((c) => c.method !== 'GET')).toEqual([]);
  });

  it('shows one that ended while the app was closed', async () => {
    const { root } = start({ 'GET /v1/purchases': [[200, { items: [{ ...pending, state: 'refunded' }] }]] });
    await sees(root, 'Your last payment');
    expect(text(root)).toContain('Refunded in full');
  });

  it('is on the buy screen too, until a new purchase is made', async () => {
    const { root } = start({
      'GET /v1/purchases': [[200, { items: [pending] }]],
      'GET /v1/rates': [[200, { rates: [] }]],
      'POST /v1/quotes': [[201, { uuid: 'q', metal: 'gold', final_rate_paise_g: 1, gst_paise_g: 0, amount_paise: 100, quantity_mg: 1,
        created_at: '2026-01-01T10:00:00Z', expires_at: '2026-01-01T10:02:00Z', expired: false }]],
    });
    await tap(root, 'Buy');
    await sees(root, 'Your last payment');
    await type(root, 'amount', '1');
    submit(root, 'amount');
    await sees(root, 'You pay');
    expect(root.querySelector<HTMLElement>('.card')!.hidden).toBe(true);
  });

  it('leaves out old payments that are finished', async () => {
    const old = { ...pending, state: 'paid', created_at: '2026-01-02T03:04:05Z' };
    const { root, server } = start({ 'GET /v1/purchases': [[200, { items: [old] }]] });
    await vi.waitFor(() => expect(server.sent('GET', '/v1/purchases')).toHaveLength(1));
    await settle();
    expect(text(root)).not.toContain('Your last payment');
  });
});

describe('the profile of a verified customer', () => {
  it('puts the verified name back and keeps the other changes', async () => {
    const stored = { first_name: 'Asha', last_name: 'Patil', address: '12 Lake Road', email: '' };
    const { root, server } = start({
      'GET /v1/profile': [[200, stored]],
      'PUT /v1/profile': [[409, { error: { code: 'name_locked' } }], [200, stored]],
    });
    await tap(root, 'Profile');
    await type(root, 'first_name', 'Usha');
    await type(root, 'last_name', 'Rao');
    await type(root, 'address', '1 New Road');
    await type(root, 'email', 'asha@example.test');
    submit(root, 'first_name');
    await sees(root, 'Your name was checked with your PAN and cannot be changed. It has been put back.');
    expect([input(root, 'first_name').value, input(root, 'last_name').value]).toEqual(['Asha', 'Patil']);
    expect([input(root, 'address').value, input(root, 'email').value]).toEqual(['1 New Road', 'asha@example.test']);
    await vi.waitFor(() => expect(find(root, 'Save')!.disabled).toBe(false));
    submit(root, 'first_name');
    await sees(root, 'Saved.');
    expect(server.sent('PUT', '/v1/profile')[1]!.body).toEqual({ ...stored, address: '1 New Road', email: 'asha@example.test' });
  });
});

describe('a withdrawal under review', () => {
  const request = {
    status: 'requested', metal: 'gold', quantity_mg: 1000, payout_type: 'cash',
    created_at: '2026-01-02T03:04:05Z', expires_at: '2026-01-09T03:04:05Z',
  };

  it('shows no code and no code time for a new request that is held', async () => {
    const { root } = start({
      'GET /v1/withdrawals': [[200, { withdrawals: [] }]],
      'POST /v1/withdrawals': [[201, { ...request, on_hold: true, otp: '482913' }]],
    });
    await tap(root, 'Withdraw');
    await type(root, 'grams', '1');
    submit(root, 'grams');
    await sees(root, 'The shop is reviewing this request. The metal stays reserved for it, and we will send you a message with a new code when it is ready.');
    expect(root.querySelector('output')).toBeNull();
    for (const hidden of ['482913', 'Your code', 'Valid until', 'Use the code sent to your mobile']) {
      expect(text(root)).not.toContain(hidden);
    }
  });

  it('is named so in the list, in place of its status', async () => {
    const { root } = start({
      'GET /v1/withdrawals': [[200, { withdrawals: [{ ...request, on_hold: true }, { ...request, metal: 'silver' }] }]],
    });
    await tap(root, 'Withdraw');
    await sees(root, 'Under review');
    const rows = [...root.querySelectorAll('.screen p')].map((p) => p.textContent).filter((row) => row?.includes('Cash'));
    expect(rows[0]).toContain('Under review');
    expect(rows[0]).not.toContain('Requested');
    // A request that says nothing about a hold is not held.
    expect(rows[1]).toContain('Requested');
    expect(rows[1]).not.toContain('Under review');
  });
});

describe('invoices and statements', () => {
  const tax = { taxable_paise: 58252, cgst_paise: 874, sgst_paise: 874, igst_paise: 0 };
  const invoice = {
    uuid: 'i1', kind: 'invoice', number: 'SHA/2627/000012', issued_at: '2026-01-02T03:04:05Z', metal: 'gold', quantity_mg: 100,
    rate_paise_g: 600000, total_paise: 60000, tax, seller: { name: 'Demo Jewellers', gstin: '24AAAAA0000A1Z5' }, buyer: { name: 'Asha' },
  };
  const totals = { opening_mg: 0, credit_mg: 100, debit_mg: 0, closing_mg: 100 };
  const statement = { uuid: 's1', month: '2026-11', gold: totals, silver: { ...totals, closing_mg: 0 } };
  const link: [number, unknown] = [200, { url: '/v1/documents/tok', expires_at: '2026-01-02T03:19:05Z' }];

  it('lists, opens and saves an invoice with a signed link', async () => {
    const { root, server } = start({
      'GET /v1/invoices': [[200, { items: [invoice], next_cursor: 'c1' }]],
      'GET /v1/invoices?cursor=c1': [[200, { items: [{ ...invoice, uuid: 'i2', number: 'SHA/2627/000011' }] }]],
      'GET /v1/invoices/i1': [[200, invoice]],
      'GET /v1/statements': [[200, { items: [] }]],
      'POST /v1/invoices/i1/download-link': [[503, { error: { code: 'links_unavailable' } }], link],
    });
    await tap(root, 'Invoices');
    await sees(root, 'SHA/2627/000012');
    await tap(root, 'Show older');
    await sees(root, 'SHA/2627/000011');
    await tap(root, 'Open');
    await sees(root, 'CGST: ₹8.74');
    expect(text(root)).toContain('Demo Jewellers 24AAAAA0000A1Z5');
    await tap(root, 'Make PDF link');
    await sees(root, 'Downloads are not available right now.');
    await tap(root, 'Make PDF link');
    await sees(root, 'Download PDF');
    const anchor = root.querySelector<HTMLAnchorElement>('a[target="_blank"]')!;
    expect(anchor.href).toBe('https://shop.test/v1/documents/tok');
    expect(server.sent('POST', '/v1/invoices/i1/download-link')).toHaveLength(2);
    await tap(root, 'Back');
    await sees(root, 'Monthly statements');
  });

  it('never links anywhere but a document of the shop', async () => {
    const { root } = start({
      'GET /v1/invoices': [[200, { items: [invoice] }]],
      'GET /v1/invoices/i1': [[200, invoice]],
      'GET /v1/statements': [[200, { items: [] }]],
      'POST /v1/invoices/i1/download-link': [[200, { url: '@evil.test/x', expires_at: '' }]],
    });
    await tap(root, 'Invoices');
    await tap(root, 'Open');
    await tap(root, 'Make PDF link');
    await sees(root, 'Something went wrong');
    expect(root.querySelector('a')).toBeNull();
  });

  it('gets the statement of an ended month, opens it and saves it', async () => {
    const { root, server } = start({
      'GET /v1/invoices': [[200, { items: [] }]],
      'GET /v1/statements': [[200, { items: [] }], [200, { items: [statement] }]],
      'POST /v1/statements': [[422, { error: { code: 'month_not_ended' } }], [201, statement]],
      'GET /v1/statements/s1': [[200, { ...statement, lines: [
        { occurred_at: '2026-11-05T05:00:00Z', type: 'buy_counter', metal: 'gold', quantity_mg: 100, amount_paise: 60000 },
      ] }]],
      'POST /v1/statements/s1/download-link': [link],
    });
    await tap(root, 'Invoices');
    await sees(root, 'No statements yet.');
    await type(root, 'month', '2026-11');
    submit(root, 'month');
    await sees(root, 'A statement can be made once the month has ended.');
    await vi.waitFor(() => expect(find(root, 'Get statement')!.disabled).toBe(false));
    submit(root, 'month');
    await sees(root, '0.000 g → 0.100 g');
    expect(server.sent('POST', '/v1/statements')[1]!.body).toEqual({ month: '2026-11' });
    await tap(root, 'Open');
    await sees(root, 'Bought at the shop');
    await tap(root, 'Make PDF link');
    await sees(root, 'Download PDF');
  });
});

describe('support', () => {
  const summary = { uuid: 't1', subject: 'Coin not received', status: 'open', last_activity_at: '2026-01-02T03:04:05Z' };
  const message = (body: string, mine = true) => ({ author_type: mine ? 'customer' : 'tenant_staff', mine, body, created_at: '2026-01-02T03:04:05Z' });
  const ticket = { ...summary, messages: [message('Where is it?'), message('On the way', false)] };

  it('opens a ticket, keeping the key while the answer is unknown', async () => {
    const { root, server } = start({
      'GET /v1/support/tickets': [[200, { items: [] }]],
      'POST /v1/support/tickets': [null, [201, ticket]],
    });
    await tap(root, 'Support');
    await sees(root, 'No tickets yet.');
    await type(root, 'subject', 'Coin not received');
    root.querySelector('textarea')!.value = 'Where is it?';
    submit(root, 'subject');
    await sees(root, 'No answer from the shop');
    await vi.waitFor(() => expect(find(root, 'Open ticket')!.disabled).toBe(false));
    submit(root, 'subject');
    await sees(root, 'On the way');
    const keys = keysOf(server, '/v1/support/tickets');
    expect(keys[1]).toBe(keys[0]);
    expect(server.sent('POST', '/v1/support/tickets')[1]!.body).toEqual({ subject: 'Coin not received', body: 'Where is it?' });
  });

  it('reads a ticket and replies', async () => {
    const { root, server } = start({
      'GET /v1/support/tickets': [[200, { items: [summary] }]],
      'GET /v1/support/tickets/t1': [[200, ticket]],
      'POST /v1/support/tickets/t1/replies': [[429, { error: { code: 'rate_limited' } }], [201, { ...ticket, messages: [...ticket.messages, message('Thank you')] }]],
    });
    await tap(root, 'Support');
    await tap(root, 'Coin not received');
    await sees(root, 'Where is it?');
    expect(text(root)).toContain('Shop');
    const box = () => root.querySelector('textarea')!;
    box().value = 'Thank you';
    box().closest('form')!.requestSubmit();
    await sees(root, 'Too many attempts.');
    expect(box().value).toBe('Thank you');
    await vi.waitFor(() => expect(find(root, 'Send reply')!.disabled).toBe(false));
    box().closest('form')!.requestSubmit();
    await vi.waitFor(() => expect(root.querySelectorAll('li')).toHaveLength(3));
    expect(box().value).toBe('');
    const keys = keysOf(server, '/v1/support/tickets/t1/replies');
    expect(keys[1]).toBe(keys[0]);
  });

  it('takes no reply on a closed ticket', async () => {
    const { root } = start({
      'GET /v1/support/tickets': [[200, { items: [summary] }]],
      'GET /v1/support/tickets/t1': [[200, { ...ticket, status: 'closed' }]],
    });
    await tap(root, 'Support');
    await tap(root, 'Coin not received');
    await sees(root, 'Closed');
    expect(root.querySelector('textarea')).toBeNull();
  });
});

describe('the menu and the back button', () => {
  const routes: Routes = {
    'GET /v1/wallet/balance': [[200, { gold_mg: 1500, silver_mg: 0 }]],
    'GET /v1/support/tickets': [[200, { items: [{ uuid: 't1', subject: 'Coin', status: 'open', last_activity_at: '' }] }]],
    'GET /v1/support/tickets/t1': [[200, { uuid: 't1', subject: 'Coin', status: 'open', messages: [] }]],
  };

  it('keeps the less used screens behind More', async () => {
    const { root } = start(routes);
    await vi.waitFor(() => expect(find(root, 'Profile')).toBeDefined());
    const direct = [...root.querySelectorAll('nav > button')].map((b) => b.textContent);
    expect(direct).toEqual(['Home', 'Buy', 'Balance', 'History']);
    expect(root.querySelector('nav summary')!.textContent).toBe('More');
    for (const label of ['Invoices', 'Support', 'KYC', 'Sign out']) expect(root.querySelector('nav details')!.textContent).toContain(label);
  });

  it('goes to the previous screen, and leaves the app from home', async () => {
    const { app, root } = start(routes);
    let press = () => undefined as void;
    const phone = { addListener: (_: string, listener: () => void) => (press = listener), exitApp: vi.fn(async () => undefined) };
    handleBack(phone, app);

    await tap(root, 'Balance');
    await sees(root, 'Your balance');
    await tap(root, 'Support');
    await tap(root, 'Coin');
    await sees(root, 'Back to tickets');
    press();
    await gone(root, 'Back to tickets');
    await sees(root, 'Your tickets');
    press();
    await sees(root, 'Your balance');
    press();
    await gone(root, 'Your balance');
    expect(phone.exitApp).not.toHaveBeenCalled();
    press();
    expect(phone.exitApp).toHaveBeenCalledOnce();
  });

  it('does not move under an open payment window', async () => {
    const quote = { uuid: 'q', metal: 'gold', final_rate_paise_g: 1, gst_paise_g: 0, amount_paise: 100, quantity_mg: 1,
      created_at: '2026-01-01T10:00:00Z', expires_at: '2026-01-01T10:02:00Z', expired: false };
    let close: (r: CheckoutResult) => void = () => undefined;
    const open = vi.fn(() => new Promise<CheckoutResult>((resolve) => (close = resolve)));
    const order = { ...quote, uuid: 'p1', state: 'awaiting_payment', rate_paise_g: 1, lock_expires_at: quote.expires_at,
      provider: 'razorpay', order_id: 'o', checkout_key: 'k' };
    const { app, root } = start(
      {
        'GET /v1/rates': [[200, { rates: [] }]],
        'POST /v1/quotes': [[201, quote]],
        'POST /v1/purchases': [[201, order]],
        'GET /v1/purchases/p1': [[200, order]],
      },
      open,
    );
    await tap(root, 'Buy');
    await type(root, 'amount', '1');
    submit(root, 'amount');
    await tap(root, 'Confirm and pay');
    await vi.waitFor(() => expect(open).toHaveBeenCalled());
    expect(app.back()).toBe(true);
    await settle();
    expect(text(root)).toContain('Buy online');
    close({ paid: false });
    await sees(root, 'The payment was not completed.');
    expect(app.back()).toBe(true);
    await gone(root, 'Buy online');
  });

  it('closes from a screen with no shop to show', () => {
    const app = new App(document.createElement('main'), {} as Api);
    app.show({ kind: 'suspended' });
    expect(app.back()).toBe(false);
  });
});
