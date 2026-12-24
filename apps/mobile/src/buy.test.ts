// @vitest-environment jsdom
import { sampleConfig } from '@digigold/config-schema';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { Api } from './api';
import { App } from './app';
import { CheckoutRequest, CheckoutResult } from './checkout';
import { fakeApi, memoryStore, TENANT } from './testing';

/** Deliberately not what any sum on the device would give: the screen must show the server's numbers as they are. */
const quote = {
  uuid: 'q1', metal: 'gold', final_rate_paise_g: 733333, gst_paise_g: 22222, amount_paise: 500000, quantity_mg: 1234,
  created_at: '2026-01-01T10:00:00Z', expires_at: '2026-01-01T10:02:30Z', expired: false,
};
/** The server's own lock for the purchase: its numbers differ a little from the quote's. */
const order = {
  uuid: 'p1', state: 'awaiting_payment', metal: 'gold', amount_paise: 500000, quantity_mg: 1233, rate_paise_g: 733999,
  created_at: '2026-01-01T10:00:00Z', lock_expires_at: '2026-01-01T10:02:00Z', provider: 'razorpay', order_id: 'order_1',
  checkout_key: 'rzp_test_key',
};
const paid = { ...order, state: 'paid' };
const session = { access_token: 'a', refresh_token: 'r', subject: { uuid: 'c1' } };
const proof: CheckoutResult = { paid: true, paymentId: 'pay_1', signature: 'sig' };

type Routes = Parameters<typeof fakeApi>[0];
const routes = (over: Routes = {}): Routes => ({
  'GET /v1/rates': [[200, { rates: [{ metal: 'gold', available: true, final_rate_paise_g: 733333 }] }]],
  'POST /v1/quotes': [[201, quote]],
  'POST /v1/purchases': [[201, order]],
  'GET /v1/purchases/p1': [[200, order]],
  'POST /v1/purchases/p1/confirm': [[200, paid]],
  'GET /v1/wallet/balance': [[200, { gold_mg: 3734, silver_mg: 0 }]],
  ...over,
});

function start(over: Routes = {}, open: (r: CheckoutRequest) => Promise<CheckoutResult> = async () => proof) {
  const store = memoryStore();
  store.data.set(`session:${TENANT}`, JSON.stringify({ access: 'a', refresh: 'r', subject: 'c1' }));
  const server = fakeApi(routes(over));
  const checkout = { open: vi.fn(open) };
  const clock = { now: 1_000_000 };
  const root = document.createElement('main');
  document.body.replaceChildren(root);
  const api = new Api({ apiOrigin: 'https://shop.test', tenantId: TENANT, fetch: server.fetch, store });
  const app = new App(root, api, { razorpay: checkout }, () => clock.now);
  app.show({ kind: 'ready', config: sampleConfig('Demo Jewellers') });
  return { root, server, store, checkout, clock };
}

const text = (root: HTMLElement) => root.textContent ?? '';
const find = (root: HTMLElement, label: string) => [...root.querySelectorAll('button')].find((b) => b.textContent === label);
const button = (root: HTMLElement, label: string) => {
  const found = find(root, label);
  if (!found) throw new Error(`no button ${label}`);
  return found;
};
async function tap(root: HTMLElement, label: string) {
  await vi.waitFor(() => expect(button(root, label).disabled).toBe(false));
  button(root, label).click();
}
const sees = (root: HTMLElement, expected: string) => vi.waitFor(() => expect(text(root)).toContain(expected));
const settle = () => new Promise((resolve) => setTimeout(resolve, 20));

/** Goes to another screen and back, waiting for the old one to be gone so that it is not read as the new one. */
async function leaveAndReturn(root: HTMLElement) {
  await tap(root, 'Home');
  await vi.waitFor(() => expect(text(root)).not.toContain('Buy online'));
  await tap(root, 'Buy');
  await sees(root, 'Buy online');
}

async function askPrice(root: HTMLElement, amount = '5000') {
  await vi.waitFor(() => expect(root.querySelector('[name="amount"]')).not.toBeNull());
  root.querySelector<HTMLInputElement>('[name="amount"]')!.value = amount;
  root.querySelector('form')!.requestSubmit();
}
async function quoted(...args: Parameters<typeof start>) {
  const s = start(...args);
  await tap(s.root, 'Buy');
  await askPrice(s.root);
  await sees(s.root, 'You pay');
  return s;
}
const keys = (server: ReturnType<typeof fakeApi>) => server.sent('POST', '/v1/purchases').map((c) => c.headers['idempotency-key']);

describe('buying online', () => {
  beforeEach(() => void vi.spyOn(console, 'error').mockImplementation(() => undefined));

  it('pays for the server price with the server order, and shows the new balance', async () => {
    const { root, server, checkout } = await quoted();
    expect(server.sent('POST', '/v1/quotes')[0]!.body).toEqual({ metal: 'gold', amount_paise: 500000 });
    expect(text(root)).toContain('Rate per gram: ₹7,333.33');
    expect(text(root)).toContain('GST per gram: ₹222.22');
    expect(text(root)).toContain('You get: 1.234 g');
    expect(text(root)).toContain('You pay: ₹5,000.00');
    expect(text(root)).toContain('Price locked for 2:30');
    await tap(root, 'Confirm and pay');
    await sees(root, 'Payment received.');
    await sees(root, 'Your balance is now 3.734 g');
    expect(text(root)).toContain('You get: 1.233 g');
    expect(server.sent('POST', '/v1/purchases')[0]!.body).toEqual({ metal: 'gold', amount_paise: 500000, displayed_rate_paise_g: 733333 });
    expect(keys(server)[0]).toMatch(/^.{8,100}$/);
    expect(checkout.open).toHaveBeenCalledWith({ key: 'rzp_test_key', orderId: 'order_1', amountPaise: 500000, timeoutSeconds: 120, wanted: expect.any(Function) });
    expect(server.sent('POST', '/v1/purchases/p1/confirm')[0]!.body).toEqual({ payment_id: 'pay_1', signature: 'sig' });
  });

  it('retries a lost purchase with the same key, inside the lock the first try made', async () => {
    const { root, server, checkout, clock } = await quoted({ 'POST /v1/purchases': [null, [502, { error: { code: 'gateway_unavailable' } }], [200, order]] });
    await tap(root, 'Confirm and pay');
    await sees(root, 'No answer from the shop');
    clock.now += 30_000;
    await tap(root, 'Confirm and pay');
    await sees(root, 'The payment service is not answering.');
    await tap(root, 'Confirm and pay');
    await sees(root, 'Payment received.');
    const sent = keys(server);
    expect(sent).toHaveLength(3);
    expect(new Set(sent).size).toBe(1);
    expect(checkout.open.mock.calls[0]![0].timeoutSeconds).toBe(90);
  });

  it('takes a new key for a new price', async () => {
    const { root, server } = await quoted({ 'POST /v1/purchases': [null] });
    await tap(root, 'Confirm and pay');
    await sees(root, 'No answer from the shop');
    await tap(root, 'Cancel');
    await askPrice(root);
    await tap(root, 'Confirm and pay');
    await vi.waitFor(() => expect(keys(server)).toHaveLength(2));
    expect(keys(server)[1]).not.toBe(keys(server)[0]);
  });

  it('makes one purchase for a double tap, also after leaving the screen', async () => {
    let answer: (r: CheckoutResult) => void = () => undefined;
    const { root, server, checkout } = await quoted({}, () => new Promise((resolve) => (answer = resolve)));
    await vi.waitFor(() => button(root, 'Confirm and pay'));
    button(root, 'Confirm and pay').click();
    button(root, 'Confirm and pay').click();
    await vi.waitFor(() => expect(checkout.open).toHaveBeenCalled());
    await leaveAndReturn(root);
    await sees(root, 'You pay');
    expect(button(root, 'Confirm and pay').disabled).toBe(true);
    answer(proof);
    await sees(root, 'Payment received.');
    expect(server.sent('POST', '/v1/purchases')).toHaveLength(1);
    expect(server.sent('POST', '/v1/quotes')).toHaveLength(1);
    expect(checkout.open).toHaveBeenCalledOnce();
  });

  it('asks the server after the checkout is closed, and reuses the order to try again', async () => {
    const answers: CheckoutResult[] = [{ paid: false }, proof];
    const { root, server, checkout } = await quoted({}, async () => answers.shift()!);
    await tap(root, 'Confirm and pay');
    await sees(root, 'The payment was not completed.');
    expect(text(root)).toContain('do not pay again');
    await tap(root, 'Confirm and pay');
    await sees(root, 'Payment received.');
    expect(server.sent('POST', '/v1/purchases')).toHaveLength(1);
    expect(checkout.open).toHaveBeenCalledTimes(2);
  });

  it('does not open the checkout again for an order paid meanwhile', async () => {
    const { root, checkout } = await quoted({ 'GET /v1/purchases/p1': [[200, order], [200, paid]] }, async () => ({ paid: false }));
    await tap(root, 'Confirm and pay');
    await sees(root, 'The payment was not completed.');
    await tap(root, 'Confirm and pay');
    await sees(root, 'Payment received.');
    expect(checkout.open).toHaveBeenCalledOnce();
  });

  it('confirms the same payment again when the answer was lost, without paying twice', async () => {
    const { root, server, checkout } = await quoted({ 'POST /v1/purchases/p1/confirm': [null, [200, paid]] });
    await tap(root, 'Confirm and pay');
    await sees(root, 'do not pay again');
    expect(find(root, 'Confirm and pay')).toBeUndefined();
    await tap(root, 'Check payment status');
    await sees(root, 'Payment received.');
    const confirms = server.sent('POST', '/v1/purchases/p1/confirm').map((c) => c.body);
    expect(confirms).toEqual([confirms[0], confirms[0]]);
    expect(checkout.open).toHaveBeenCalledOnce();
  });

  it('does not send a refused proof again', async () => {
    const { root, server } = await quoted({ 'POST /v1/purchases/p1/confirm': [[422, { error: { code: 'bad_payment_proof' } }]] });
    await tap(root, 'Confirm and pay');
    await sees(root, 'We could not verify this payment.');
    await tap(root, 'Check payment status');
    await vi.waitFor(() => expect(server.sent('GET', '/v1/purchases/p1')).toHaveLength(1));
    expect(server.sent('POST', '/v1/purchases/p1/confirm')).toHaveLength(1);
  });

  it('shows a refund, not a balance, for money that could not be used', async () => {
    const { root } = await quoted({ 'POST /v1/purchases/p1/confirm': [[200, { ...order, state: 'refund_pending' }]] });
    await tap(root, 'Confirm and pay');
    await sees(root, 'A full refund is on its way.');
    expect(text(root)).not.toContain('Your balance is now');
  });

  it('cannot pay once the price lock has run out', async () => {
    const { root, server, clock } = await quoted();
    clock.now += 150_000;
    await sees(root, 'This price has expired.');
    expect(button(root, 'Confirm and pay').disabled).toBe(true);
    expect(server.sent('POST', '/v1/purchases')).toHaveLength(0);
    await tap(root, 'Get a new price');
    await vi.waitFor(() => expect(root.querySelector('[name="amount"]')).not.toBeNull());
  });

  it('expires the price when the server says its lock ran out', async () => {
    const { root, checkout } = await quoted({ 'POST /v1/purchases': [[410, { error: { code: 'lock_expired' } }]] });
    await tap(root, 'Confirm and pay');
    await sees(root, 'This price has expired.');
    expect(button(root, 'Confirm and pay').disabled).toBe(true);
    expect(checkout.open).not.toHaveBeenCalled();
  });

  it('blocks a price that moved and loads the prices again', async () => {
    const { root, server, checkout } = await quoted({ 'POST /v1/purchases': [[409, { error: { code: 'price_moved' } }]] });
    await tap(root, 'Confirm and pay');
    await sees(root, 'The price has changed.');
    expect(button(root, 'Confirm and pay').disabled).toBe(true);
    await vi.waitFor(() => expect(server.sent('GET', '/v1/rates')).toHaveLength(2));
    expect(checkout.open).not.toHaveBeenCalled();
  });

  it('says so when the shop takes no online payment', async () => {
    const { root } = await quoted({ 'POST /v1/purchases': [[404, { error: { code: 'not_found' } }]] });
    await tap(root, 'Confirm and pay');
    await sees(root, 'This shop does not take online payments yet.');
    expect(button(root, 'Confirm and pay').disabled).toBe(true);
  });

  it('says so when the checkout cannot be opened, and can try again', async () => {
    let fails = true;
    const { root, server } = await quoted({}, async () => {
      if (fails) throw new Error('no script');
      return proof;
    });
    await tap(root, 'Confirm and pay');
    await sees(root, 'The payment window could not be opened.');
    expect(text(root)).not.toContain('do not pay again');
    fails = false;
    await tap(root, 'Confirm and pay');
    await sees(root, 'Payment received.');
    expect(server.sent('POST', '/v1/purchases')).toHaveLength(1);
  });

  it('refuses an amount it cannot read, sending nothing', async () => {
    const { root, server } = start();
    await tap(root, 'Buy');
    await askPrice(root, '12.345');
    await sees(root, 'Enter a valid amount.');
    expect(server.sent('POST', '/v1/quotes')).toHaveLength(0);
  });

  it('opens no checkout for a customer who signed out while the order was being made', async () => {
    const { root, server, checkout } = await quoted({ 'POST /v1/auth/logout': [[204, null]] });
    await tap(root, 'Confirm and pay');
    button(root, 'Sign out').click();
    await vi.waitFor(() => expect(text(root)).not.toContain('Sign out'));
    await settle();
    expect(checkout.open).not.toHaveBeenCalled();
    await tap(root, 'Buy');
    await sees(root, 'Sign in to buy online');
    expect(text(root)).not.toContain('You pay');
    expect(server.sent('POST', '/v1/purchases/p1/confirm')).toHaveLength(0);
  });

  it('opens no checkout while the sign out is still being sent', async () => {
    const { root, server, checkout } = await quoted();
    let release: () => void = () => undefined;
    const held = new Promise<void>((resolve) => (release = resolve));
    server.hold = (path) => (path === '/v1/auth/logout' ? held : undefined);
    await tap(root, 'Confirm and pay');
    button(root, 'Sign out').click();
    await vi.waitFor(() => expect(server.sent('POST', '/v1/auth/logout')).toHaveLength(1));
    await settle();
    expect(checkout.open).not.toHaveBeenCalled();
    release();
  });

  it('says when a status check found nothing new', async () => {
    const { root } = await quoted({}, async () => ({ paid: false }));
    await tap(root, 'Confirm and pay');
    await sees(root, 'The payment was not completed.');
    expect(text(root)).not.toContain('has not arrived yet');
    await tap(root, 'Check payment status');
    await sees(root, 'The payment has not arrived yet.');
  });

  it('asks for a sign in on the screen now showing when the session ends during a payment', async () => {
    let answer: (r: CheckoutResult) => void = () => undefined;
    const { root, checkout } = await quoted(
      { 'POST /v1/purchases/p1/confirm': [[401, {}]], 'POST /v1/auth/refresh': [[401, {}]] },
      () => new Promise((resolve) => (answer = resolve)),
    );
    await tap(root, 'Confirm and pay');
    await vi.waitFor(() => expect(checkout.open).toHaveBeenCalled());
    await leaveAndReturn(root);
    await sees(root, 'You pay');
    answer(proof);
    await sees(root, 'Sign in to buy online');
  });

  it('keeps a payment when the session only later names the customer', async () => {
    const { root, store } = start({ 'POST /v1/purchases/p1/confirm': [null] });
    const named = (subject?: string) => store.data.set(`session:${TENANT}`, JSON.stringify({ access: 'a', refresh: 'r', subject }));
    named();
    await tap(root, 'Buy');
    await askPrice(root);
    await tap(root, 'Confirm and pay');
    await sees(root, 'do not pay again');
    named('c1');
    await leaveAndReturn(root);
    await sees(root, 'do not pay again');
  });

  it.each([
    ['the same customer', 'c1', true],
    ['another customer', 'c2', false],
  ])('after the session ends, keeps the price only for %s', async (_, uuid, kept) => {
    const { root } = await quoted({
      'POST /v1/purchases': [[401, {}]],
      'POST /v1/auth/refresh': [[401, {}]],
      'POST /v1/auth/customer/otp/request': [[202, {}]],
      'POST /v1/auth/customer/otp/verify': [[200, { ...session, subject: { uuid } }]],
    });
    await tap(root, 'Confirm and pay');
    await tap(root, 'Sign in to buy online');
    root.querySelector<HTMLInputElement>('[name="phone"]')!.value = '9000000001';
    root.querySelector('form')!.requestSubmit();
    await sees(root, 'Code sent to your mobile');
    root.querySelector<HTMLInputElement>('[name="otp"]')!.value = '123456';
    root.querySelector('form')!.requestSubmit();
    await sees(root, 'Sign out');
    if (kept) await sees(root, 'You pay');
    else {
      await vi.waitFor(() => expect(root.querySelector('[name="amount"]')).not.toBeNull());
      expect(text(root)).not.toContain('You pay');
    }
  });
});
