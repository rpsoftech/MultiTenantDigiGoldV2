// @vitest-environment jsdom
import { sampleConfig } from '@digigold/config-schema';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { Api } from './api';
import { App } from './app';
import { fakeApi, memoryStore, TENANT } from './testing';

const config = sampleConfig('Demo Jewellers');
const signedInStore = () => {
  const store = memoryStore();
  store.data.set(`session:${TENANT}`, JSON.stringify({ access: 'a', refresh: 'r' }));
  return store;
};

function start(routes: Parameters<typeof fakeApi>[0], store = signedInStore()) {
  const server = fakeApi(routes);
  const root = document.createElement('main');
  const app = new App(root, new Api({ apiOrigin: 'https://shop.test', tenantId: TENANT, fetch: server.fetch, store }));
  app.show({ kind: 'ready', config });
  return { app, root, server, store };
}

const text = (root: HTMLElement) => root.textContent ?? '';
const button = (root: HTMLElement, label: string) => {
  const found = [...root.querySelectorAll('button')].find((b) => b.textContent === label);
  if (!found) throw new Error(`no button ${label}`);
  return found;
};
/** The button is there once the step before it has finished. */
async function tap(root: HTMLElement, label: string) {
  await vi.waitFor(() => button(root, label));
  button(root, label).click();
}
function type(root: HTMLElement, name: string, value: string) {
  const input = root.querySelector<HTMLInputElement | HTMLSelectElement>(`[name="${name}"]`)!;
  input.value = value;
  input.dispatchEvent(new Event('change'));
}
const submit = (root: HTMLElement) => root.querySelector('form')!.requestSubmit();
const sees = (root: HTMLElement, expected: string) => vi.waitFor(() => expect(text(root)).toContain(expected));

/** Lets every call already under way finish. */
const settle = () => new Promise((resolve) => setTimeout(resolve, 20));

const noPlans: [number, unknown] = [200, { sips: [] }];
const noRequests: [number, unknown] = [200, { withdrawals: [] }];

describe('customer screens', () => {
  beforeEach(() => void vi.spyOn(console, 'error').mockImplementation(() => undefined));

  const stored = { first_name: 'Asha', last_name: '', address: '12 Lake Road', email: '' };

  it('shows the profile and saves the whole of it', async () => {
    const { root, server } = start({
      'GET /v1/profile': [[200, stored]],
      'PUT /v1/profile': [[200, stored]],
    });
    await tap(root, 'Profile');
    await sees(root, 'printed on your invoices');
    expect(root.querySelector<HTMLInputElement>('[name="address"]')!.value).toBe('12 Lake Road');
    type(root, 'last_name', 'Patil');
    submit(root);
    await sees(root, 'Saved.');
    expect(server.sent('PUT', '/v1/profile')[0]!.body).toEqual({ ...stored, last_name: 'Patil' });
  });

  it('does not save a profile without a name', async () => {
    const { root, server } = start({ 'GET /v1/profile': [[200, stored]] });
    await tap(root, 'Profile');
    await sees(root, 'printed on your invoices');
    type(root, 'first_name', '  ');
    submit(root);
    await sees(root, 'Enter your first name.');
    expect(server.sent('PUT', '/v1/profile')).toHaveLength(0);
  });

  it('asks for a sign in, then shows the screen that was wanted', async () => {
    const { root, server } = start(
      {
        'POST /v1/auth/customer/otp/request': [[202, {}]],
        'POST /v1/auth/customer/otp/verify': [
          [401, { error: { code: 'invalid_otp' } }],
          [200, { access_token: 'a', refresh_token: 'r' }],
        ],
        'GET /v1/wallet/balance': [[200, { gold_mg: 1500, silver_mg: 0 }]],
      },
      memoryStore(),
    );
    await tap(root, 'Balance');
    await sees(root, 'Mobile number');
    type(root, 'phone', '9000000001');
    submit(root);
    await sees(root, 'Code sent to your mobile');
    type(root, 'otp', '000000');
    submit(root);
    await sees(root, 'Wrong or expired code.');
    await vi.waitFor(() => expect(button(root, 'Sign in').disabled).toBe(false));
    type(root, 'otp', '123456');
    submit(root);
    await sees(root, 'Gold: 1.500 g');
    expect(server.sent('POST', '/v1/auth/customer/otp/verify')[1]!.body).toEqual({ phone: '9000000001', otp: '123456' });
  });

  it('asks for the code for the number it sent it to', async () => {
    const { root, server } = start(
      {
        'POST /v1/auth/customer/otp/request': [[202, {}]],
        'POST /v1/auth/customer/otp/verify': [[200, { access_token: 'a', refresh_token: 'r' }]],
      },
      memoryStore(),
    );
    await tap(root, 'Balance');
    await sees(root, 'Mobile number');
    type(root, 'phone', '9000000001');
    submit(root);
    type(root, 'phone', '9000000002');
    await sees(root, 'Code sent to your mobile');
    type(root, 'otp', '123456');
    submit(root);
    await vi.waitFor(() => expect(server.sent('POST', '/v1/auth/customer/otp/verify')).toHaveLength(1));
    expect(server.sent('POST', '/v1/auth/customer/otp/verify')[0]!.body).toEqual({ phone: '9000000001', otp: '123456' });
  });

  it('goes back to the sign in when the session is over', async () => {
    const { root } = start({
      'GET /v1/wallet/balance': [[401, {}]],
      'POST /v1/auth/refresh': [[401, {}]],
    });
    await tap(root, 'Balance');
    await sees(root, 'Mobile number');
  });

  it('pages through the history', async () => {
    const entry = (kind: string) => ({ kind, metal: 'gold', quantity_mg: 100, amount_paise: 65000, created_at: '2026-01-02T03:04:05Z' });
    const { root } = start({
      'GET /v1/wallet/passbook': [[200, { entries: [entry('buy_counter')], next_before: 'e1' }]],
      'GET /v1/wallet/passbook?before=e1': [[200, { entries: [entry('withdrawal')] }]],
    });
    await tap(root, 'History');
    await sees(root, 'Bought at the shop');
    await tap(root, 'Show older');
    expect(button(root, 'Show older').disabled).toBe(true);
    await sees(root, 'Withdrawal');
    expect(root.querySelectorAll('li')).toHaveLength(2);
    expect(text(root)).not.toContain('Show older');
  });

  it('shows the prices for buying at the shop without a sign in', async () => {
    const { root } = start(
      {
        'GET /v1/rates': [
          [200, { rates: [{ metal: 'gold', available: true, final_rate_paise_g: 650000 }, { metal: 'silver', available: false }] }],
        ],
      },
      memoryStore(),
    );
    await tap(root, 'Buy');
    await sees(root, 'Gold: ₹6,500.00');
    expect(text(root)).toContain('Silver: Price not available right now');
  });

  it('starts a plan, reusing the key while the answer is unknown', async () => {
    const { root, server } = start({
      'GET /v1/sips': [noPlans],
      'POST /v1/sips': [null, [422, { error: { code: 'sip_not_available' } }], [201, {}]],
    });
    await tap(root, 'SIP');
    await sees(root, 'You have no savings plan.');
    type(root, 'amount', '500');
    type(root, 'frequency', 'weekly');
    type(root, 'day_of_week', '3');
    const attempt = async (expected: string) => {
      await vi.waitFor(() => expect(button(root, 'Start plan').disabled).toBe(false));
      submit(root);
      await sees(root, expected);
    };
    await attempt('No answer from the shop');
    await attempt('cannot take SIP payments');
    await attempt('Your plan has started.');

    const posts = server.sent('POST', '/v1/sips');
    expect(posts[0]!.body).toEqual({ metal: 'gold', amount_paise: 50000, frequency: 'weekly', day_of_week: 3 });
    const keys = posts.map((c) => c.headers['idempotency-key']);
    expect(keys[1]).toBe(keys[0]);
    // A definite refusal ends the try: the next one is a new request.
    expect(keys[2]).not.toBe(keys[1]);
  });

  it('pauses and cancels a plan, asking before cancelling', async () => {
    const plan = { uuid: 'p1', metal: 'gold', amount_paise: 10000, frequency: 'daily', status: 'active' };
    const { root, server } = start({
      'GET /v1/sips': [[200, { sips: [plan] }], [200, { sips: [{ ...plan, status: 'paused' }] }]],
      'POST /v1/sips/p1/pause': [[200, {}]],
      'POST /v1/sips/p1/cancel': [[200, {}]],
    });
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false);
    await tap(root, 'SIP');
    await tap(root, 'Pause');
    await sees(root, 'Paused');
    await tap(root, 'Cancel plan');
    await settle();
    expect(confirm).toHaveBeenCalledOnce();
    expect(server.sent('POST', '/v1/sips/p1/cancel')).toHaveLength(0);
    confirm.mockReturnValue(true);
    await tap(root, 'Cancel plan');
    await vi.waitFor(() => expect(server.sent('POST', '/v1/sips/p1/cancel')).toHaveLength(1));
  });

  it('holds the other buttons of a plan while one change is being made', async () => {
    const plan = { uuid: 'p1', metal: 'gold', amount_paise: 10000, frequency: 'daily', status: 'active' };
    const { root } = start({
      'GET /v1/sips': [[200, { sips: [plan] }]],
      'POST /v1/sips/p1/pause': [[500, {}]],
    });
    await tap(root, 'SIP');
    await tap(root, 'Pause');
    expect(button(root, 'Cancel plan').disabled).toBe(true);
    await sees(root, 'Something went wrong');
    expect(button(root, 'Cancel plan').disabled).toBe(false);
    expect(button(root, 'Pause').disabled).toBe(false);
  });

  it('asks to withdraw and shows the code once', async () => {
    const { root, server, store } = start({
      'GET /v1/withdrawals': [noRequests],
      'POST /v1/withdrawals': [
        [422, { error: { code: 'insufficient_balance' } }],
        [201, { otp: '482913', expires_at: '2026-01-02T03:04:05Z' }],
      ],
    });
    await tap(root, 'Withdraw');
    await sees(root, 'You have no requests.');
    type(root, 'grams', '1.25');
    type(root, 'payout_type', 'coin');
    submit(root);
    await sees(root, 'You do not have enough balance.');
    await vi.waitFor(() => expect(button(root, 'Get a code').disabled).toBe(false));
    submit(root);
    await sees(root, '482913');
    expect(text(root)).toContain('Valid until 2 Jan 2026');
    expect(server.sent('POST', '/v1/withdrawals')[1]!.body).toEqual({ metal: 'gold', quantity_mg: 1250, payout_type: 'coin' });
    expect([...store.data.values()].join()).not.toContain('482913');
    await tap(root, 'Home');
    await vi.waitFor(() => expect(text(root)).not.toContain('482913'));
  });

  it('reuses the withdrawal key while the answer is unknown', async () => {
    const { root, server } = start({
      'GET /v1/withdrawals': [noRequests],
      'POST /v1/withdrawals': [null, [500, {}], [422, { error: { code: 'insufficient_balance' } }], [201, {}]],
    });
    await tap(root, 'Withdraw');
    await sees(root, 'You have no requests.');
    type(root, 'grams', '1');
    for (let n = 1; n <= 4; n++) {
      await vi.waitFor(() => expect(button(root, 'Get a code').disabled).toBe(false));
      submit(root);
      await vi.waitFor(() => expect(server.sent('POST', '/v1/withdrawals')).toHaveLength(n));
      await settle();
    }
    const keys = server.sent('POST', '/v1/withdrawals').map((c) => c.headers['idempotency-key']);
    expect(keys[1]).toBe(keys[0]);
    expect(keys[2]).toBe(keys[0]);
    expect(keys[3]).not.toBe(keys[0]);
    expect(text(root)).toContain('Use the code sent to your mobile.');
  });

  it('drops the idempotency keys on sign out', async () => {
    const { root, server } = start({
      'GET /v1/withdrawals': [noRequests],
      'GET /v1/sips': [noPlans],
      'POST /v1/withdrawals': [null],
      'POST /v1/sips': [null],
      'POST /v1/auth/logout': [[204, null]],
      'POST /v1/auth/customer/otp/request': [[202, {}]],
      'POST /v1/auth/customer/otp/verify': [[200, { access_token: 'a2', refresh_token: 'r2' }]],
    });
    const forms = [
      { tab: 'Withdraw', field: 'grams', path: '/v1/withdrawals' },
      { tab: 'SIP', field: 'amount', path: '/v1/sips' },
    ];
    const attempt = async ({ tab, field, path }: (typeof forms)[number], count: number) => {
      await tap(root, tab);
      await vi.waitFor(() => expect(root.querySelector(`[name="${field}"]`)).not.toBeNull());
      type(root, field, '1');
      submit(root);
      await vi.waitFor(() => expect(server.sent('POST', path)).toHaveLength(count));
      await settle();
    };
    for (const f of forms) await attempt(f, 1);
    await tap(root, 'Sign out');
    await vi.waitFor(() => expect(text(root)).not.toContain('Sign out'));
    await tap(root, 'Balance');
    await sees(root, 'Mobile number');
    type(root, 'phone', '9000000002');
    submit(root);
    await sees(root, 'Code sent to your mobile');
    type(root, 'otp', '123456');
    submit(root);
    await sees(root, 'Sign out');
    for (const f of forms) await attempt(f, 2);
    for (const { path } of forms) {
      const [before, after] = server.sent('POST', path).map((c) => c.headers['idempotency-key']);
      expect(after).not.toBe(before);
    }
  });

  it('sends one request for a double tap', async () => {
    const { root, server } = start({ 'GET /v1/withdrawals': [noRequests], 'POST /v1/withdrawals': [[201, { otp: '111111' }]] });
    await tap(root, 'Withdraw');
    await sees(root, 'You have no requests.');
    type(root, 'grams', '1');
    submit(root);
    submit(root);
    await sees(root, '111111');
    // The answer named no expiry, so none is promised.
    expect(text(root)).not.toContain('Valid until');
    expect(server.sent('POST', '/v1/withdrawals')).toHaveLength(1);
  });

  it('keeps what is being typed when a newer page config arrives', async () => {
    const { app, root } = start({ 'GET /v1/withdrawals': [noRequests] });
    await tap(root, 'Withdraw');
    await sees(root, 'You have no requests.');
    type(root, 'grams', '2');
    app.show({ kind: 'ready', config: sampleConfig('New Name') });
    await settle();
    expect(text(root)).toContain('New Name');
    expect(root.querySelector<HTMLInputElement>('[name="grams"]')!.value).toBe('2');
  });

  it('drops the screens when the shop is suspended, and signs out on request', async () => {
    const { app, root, store } = start({ 'POST /v1/auth/logout': [[204, null]] });
    await tap(root, 'Sign out');
    await vi.waitFor(() => expect(store.data.size).toBe(0));
    await vi.waitFor(() => expect(text(root)).not.toContain('Sign out'));
    app.show({ kind: 'suspended' });
    expect(root.querySelector('nav')).toBeNull();
    expect(text(root)).toContain('not available at the moment');
  });
});
