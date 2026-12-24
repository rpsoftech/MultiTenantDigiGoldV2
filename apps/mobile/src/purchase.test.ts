import { describe, expect, it, vi } from 'vitest';
import { Api } from './api';
import { PurchaseFlow } from './purchase';

const quote = {
  uuid: 'q1', metal: 'gold', final_rate_paise_g: 700000, gst_paise_g: 0, amount_paise: 500000, quantity_mg: 714,
  created_at: '2026-01-01T10:00:00Z', expires_at: '2026-01-01T10:02:30Z', expired: false,
};
const order = {
  uuid: 'p1', state: 'awaiting_payment', metal: 'gold', amount_paise: 500000, quantity_mg: 714, rate_paise_g: 700000,
  created_at: '2026-01-01T10:00:00Z', lock_expires_at: '2026-01-01T10:02:00Z', provider: 'razorpay', order_id: 'order_1',
  checkout_key: 'rzp_test_key',
};

/** A flow with a price asked for, whose purchase call answers only when the test says. */
async function held() {
  let answer: (value: unknown) => void = () => undefined;
  const authed = vi.fn((path: string) => (path === '/v1/quotes' ? Promise.resolve(quote) : new Promise((resolve) => (answer = resolve))));
  const checkout = { open: vi.fn(async () => ({ paid: false as const })) };
  const flow = new PurchaseFlow({ authed } as unknown as Api, { razorpay: checkout }, () => 0);
  await flow.quote('gold', 500000);
  const purchases = () => authed.mock.calls.filter(([path]) => path === '/v1/purchases');
  return { flow, checkout, purchases, answer: (value: unknown) => answer(value) };
}

describe('PurchaseFlow', () => {
  it('runs one payment at a time', async () => {
    const { flow, purchases } = await held();
    void flow.pay();
    void flow.pay();
    expect(purchases()).toHaveLength(1);
  });

  it('drops a price or a confirmation that arrives after a reset', async () => {
    let answer: (value: unknown) => void = () => undefined;
    let pending = '/v1/quotes';
    const ready: Record<string, unknown> = { '/v1/quotes': quote, '/v1/purchases': order };
    const authed = vi.fn((path: string) => (path === pending ? new Promise((resolve) => (answer = resolve)) : Promise.resolve(ready[path])));
    const checkout = { open: vi.fn(async () => ({ paid: true as const, paymentId: 'pay_1', signature: 'sig' })) };
    const flow = new PurchaseFlow({ authed } as unknown as Api, { razorpay: checkout }, () => 0);
    const asking = flow.quote('gold', 500000);
    flow.reset();
    answer(quote);
    await asking;
    expect(flow.attempt).toBeNull();

    pending = '/v1/purchases/p1/confirm';
    await flow.quote('gold', 500000);
    const paying = flow.pay();
    await vi.waitFor(() => expect(authed.mock.calls.at(-1)![0]).toBe(pending));
    flow.reset();
    answer({ ...order, state: 'paid' });
    await paying;
    expect(flow.attempt).toBeNull();
    expect(flow.busy).toBe(false);
  });

  it('opens no checkout for an order that arrives after a reset', async () => {
    const { flow, checkout, answer } = await held();
    const paying = flow.pay();
    flow.reset();
    await flow.quote('gold', 500000);
    answer(order);
    await paying;
    expect(checkout.open).not.toHaveBeenCalled();
    expect(flow.attempt!.purchase).toBeNull();
  });

  it.each(['the status check', 'a confirmation retried'])('reads no balance when %s answers after a reset', async (kind) => {
    let answer: (value: unknown) => void = () => undefined;
    let hold = false;
    const confirms = kind === 'a confirmation retried';
    const authed = vi.fn((path: string) => {
      if (hold) return new Promise((resolve) => (answer = resolve));
      if (path === '/v1/quotes') return Promise.resolve(quote);
      // The first confirmation settles nothing, so that there is something to check again.
      return Promise.resolve(order);
    });
    const result = confirms ? { paid: true as const, paymentId: 'pay_1', signature: 'sig' } : { paid: false as const };
    const flow = new PurchaseFlow({ authed } as unknown as Api, { razorpay: { open: vi.fn(async () => result) } }, () => 0);
    await flow.quote('gold', 500000);
    await flow.pay();
    hold = true;
    const checking = flow.check();
    flow.reset();
    hold = false;
    answer({ ...order, state: 'paid' });
    await checking;
    expect(authed.mock.calls.map(([path]) => path)).not.toContain('/v1/wallet/balance');
  });

  it.each(['the confirmation', 'the read after a closed checkout'])('reads no balance when %s answers after a reset', async (kind) => {
    let answer: (value: unknown) => void = () => undefined;
    const last = kind === 'the confirmation' ? '/v1/purchases/p1/confirm' : '/v1/purchases/p1';
    const result = kind === 'the confirmation' ? { paid: true as const, paymentId: 'pay_1', signature: 'sig' } : { paid: false as const };
    const authed = vi.fn((path: string) => {
      if (path === last) return new Promise((resolve) => (answer = resolve));
      return Promise.resolve(path === '/v1/quotes' ? quote : order);
    });
    const flow = new PurchaseFlow({ authed } as unknown as Api, { razorpay: { open: vi.fn(async () => result) } }, () => 0);
    await flow.quote('gold', 500000);
    const paying = flow.pay();
    await vi.waitFor(() => expect(authed.mock.calls.at(-1)![0]).toBe(last));
    flow.reset();
    answer({ ...order, state: 'paid' });
    await paying;
    expect(authed.mock.calls.map(([path]) => path)).not.toContain('/v1/wallet/balance');
  });
});
