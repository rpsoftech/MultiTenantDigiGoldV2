import { PLATFORM_ID } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { BuySection } from '@digigold/config-schema';
import { ApiClient } from '../../api/api-client';
import { ApiError } from '../../api/api-error';
import { Purchase, Quote } from '../../api/types';
import { CHECKOUTS } from '../../checkout/payment-checkout';
import { VAULT_API } from '../../api/vault-api';
import { NOW } from '../../core/clock';
import { BuySectionComponent } from './buy.component';
import { expectAllTranslated, markedTranslation, settle } from '../../../testing/dom';

const section: BuySection = { type: 'buy', variant: 'stacked', props: { titleKey: 'buy.title', metals: ['gold', 'silver'] } };

/** Deliberately not what any client sum would give: the screen must show the server's numbers as they are. */
const quote: Quote = {
  uuid: 'q-1', metal: 'gold', mode: 'dynamic',
  base_rate_paise_g: 700000, margin_paise_g: 11111, gst_paise_g: 22222, final_rate_paise_g: 733333,
  gst_bps: 300, amount_paise: 500000, quantity_mg: 1234,
  created_at: '2026-01-01T10:00:00Z', expires_at: '2026-01-01T10:02:30Z', expired: false,
};
/** The server's own lock: a slightly different weight than the quote, which the screen must then show. */
const order: Purchase = {
  uuid: 'p-1', state: 'awaiting_payment', metal: 'gold', amount_paise: 500000, quantity_mg: 1233, rate_paise_g: 733999,
  lock_expires_at: '2026-01-01T10:02:00Z', created_at: '2026-01-01T10:00:00Z', provider: 'razorpay', order_id: 'order_1',
  checkout_key: 'rzp_test_key',
};
const paidOrder: Purchase = { ...order, state: 'paid' };
const openRates = [{ metal: 'gold', available: true, final_rate_paise_g: 733333 }];

let t = 0;
function setup(over: { api?: Partial<Record<string, any>>; vault?: Partial<Record<string, any>>; open?: any } = {}) {
  const seen = new Set<string>();
  const api = { rates: vi.fn().mockResolvedValue(openRates), createQuote: vi.fn().mockResolvedValue(quote), ...over.api };
  const vault = {
    createPurchase: vi.fn().mockResolvedValue(order),
    getPurchase: vi.fn().mockResolvedValue(order),
    confirmPurchase: vi.fn().mockResolvedValue(paidOrder),
    balance: vi.fn().mockResolvedValue({ gold_mg: 3734, silver_mg: 0 }),
    ...over.vault,
  };
  const checkout = { open: over.open ?? vi.fn().mockResolvedValue({ paid: true, paymentId: 'pay_1', signature: 'sig' }) };
  TestBed.configureTestingModule({
    providers: [
      { provide: ApiClient, useValue: api },
      { provide: VAULT_API, useValue: vault },
      { provide: CHECKOUTS, useValue: { razorpay: checkout } },
      { provide: NOW, useValue: () => t },
      markedTranslation(seen),
    ],
  });
  const f = TestBed.createComponent(BuySectionComponent);
  f.componentRef.setInput('section', section);
  return { f, api, vault, checkout, seen };
}

async function type(f: any, id: string, value: string) {
  const el = (f.nativeElement as HTMLElement).querySelector<HTMLInputElement>(id)!;
  el.value = value;
  el.dispatchEvent(new Event('input'));
  f.detectChanges();
}
const submit = async (f: any) => {
  (f.nativeElement as HTMLElement).querySelector('form')!.dispatchEvent(new Event('submit'));
  await settle(f);
};
const text = (f: any) => (f.nativeElement as HTMLElement).textContent!;
const button = (f: any, key: string) =>
  Array.from((f.nativeElement as HTMLElement).querySelectorAll('button')).find((b) => b.textContent!.includes(key)) as HTMLButtonElement;

async function quoted(over: Parameters<typeof setup>[0] = {}) {
  const s = setup(over);
  await settle(s.f);
  await type(s.f, '#buy-amount', '5000');
  await submit(s.f);
  return s;
}

describe('BuySectionComponent', () => {
  beforeEach(() => {
    t = 0;
    vi.useFakeTimers();
  });
  afterEach(() => vi.useRealTimers());

  it('asks the server for the amount in paise and shows the live rate as display only', async () => {
    const { f, api } = setup();
    await settle(f);
    expect(text(f)).toContain('₹7,333.33');
    expect(text(f)).toContain('⟦buy.displayOnly⟧');
    await type(f, '#buy-amount', '5000');
    await submit(f);
    expect(api.createQuote).toHaveBeenCalledWith({ metal: 'gold', amount_paise: 500000 });
  });

  it('shows the server quote exactly, never a client sum or product', async () => {
    const { f } = await quoted();
    const t1 = text(f);
    expect(t1).toContain('₹7,333.33'); // final rate as sent, not base + margin + gst
    expect(t1).toContain('₹222.22');
    expect(t1).toContain('1.234 g');
    expect(t1).toContain('₹5,000.00');
    expect(t1).not.toContain('₹7,000.00'); // base rate is not shown or re-added
  });

  it('shows the lock countdown from the server timestamps and announces it politely', async () => {
    const { f } = await quoted();
    const el = f.nativeElement as HTMLElement;
    expect(el.querySelector('[role=timer] strong')?.textContent).toBe('2:30');
    expect(el.querySelector('[role=status][aria-live=polite]')).not.toBeNull();
  });

  it('expired quote: countdown ends, confirm is off, a new price is offered', async () => {
    const { f, vault } = await quoted();
    t += 150_000;
    vi.advanceTimersByTime(150_000);
    await settle(f);
    expect(text(f)).toContain('⟦error.quoteExpired⟧');
    expect(f.nativeElement.querySelector('[role=alert]')).not.toBeNull();
    expect(button(f, 'buy.confirm').disabled).toBe(true);
    await f.componentInstance.pay();
    expect(vault.createPurchase).not.toHaveBeenCalled();
    expect(button(f, 'buy.newPrice')).toBeTruthy();
    button(f, 'buy.newPrice').click();
    await settle(f);
    expect(f.nativeElement.querySelector('#buy-amount')).not.toBeNull();
  });

  it('expired quote reported by the server on confirm', async () => {
    const { f } = await quoted({ vault: { createPurchase: vi.fn().mockRejectedValue(new ApiError(410, 'quote_expired')) } });
    button(f, 'buy.confirm').click();
    await settle(f);
    expect(text(f)).toContain('⟦error.quoteExpired⟧');
    expect(button(f, 'buy.confirm').disabled).toBe(true);
  });

  it('market closed from the rate list: shows the notice and blocks asking for a price', async () => {
    const { f, api } = setup({ api: { rates: vi.fn().mockResolvedValue([{ metal: 'gold', available: false, reason: 'market_closed' }]) } });
    await settle(f);
    expect(text(f)).toContain('⟦error.marketClosed⟧');
    expect(f.nativeElement.querySelector('[role=alert]')).not.toBeNull();
    expect(button(f, 'buy.getPrice').disabled).toBe(true);
    expect(api.createQuote).not.toHaveBeenCalled();
  });

  it('market closed from the quote call', async () => {
    const { f } = setup({ api: { createQuote: vi.fn().mockRejectedValue(new ApiError(503, 'market_closed')) } });
    await settle(f);
    await type(f, '#buy-amount', '5000');
    await submit(f);
    expect(text(f)).toContain('⟦error.marketClosed⟧');
  });

  it('refusal codes map to messages, not server text', async () => {
    const { f } = setup({ api: { createQuote: vi.fn().mockRejectedValue(new ApiError(422, 'over_limit', 'raw server text')) } });
    await settle(f);
    await type(f, '#buy-amount', '5000');
    await submit(f);
    expect(text(f)).toContain('⟦error.overLimit⟧');
    expect(text(f)).not.toContain('raw server text');
  });

  it('rejects bad amounts before calling the server', async () => {
    const { f, api } = setup();
    await settle(f);
    await type(f, '#buy-amount', '12.345');
    await submit(f);
    expect(text(f)).toContain('⟦error.invalidAmount⟧');
    expect(api.createQuote).not.toHaveBeenCalled();
  });

  it('confirms the exact quote with one idempotency key, pays the server order, then shows the new balance', async () => {
    const { f, vault, checkout } = await quoted();
    button(f, 'buy.confirm').click();
    await settle(f);
    expect(vault.createPurchase).toHaveBeenCalledTimes(1);
    const [req, key] = vault.createPurchase.mock.calls[0];
    expect(req).toEqual({ metal: 'gold', amount_paise: 500000, displayed_rate_paise_g: 733333 });
    expect(key).toMatch(/^[0-9a-f-]{36}$/);
    expect(checkout.open).toHaveBeenCalledWith({ key: 'rzp_test_key', orderId: 'order_1', amountPaise: 500000, timeoutSeconds: 120 });
    expect(vault.confirmPurchase).toHaveBeenCalledWith('p-1', { payment_id: 'pay_1', signature: 'sig' });
    expect(text(f)).toContain('1.233 g'); // what the server locked for the order
    expect(text(f)).toContain('₹7,339.99');
    expect(text(f)).toContain('⟦buy.paid⟧');
    expect(text(f)).toContain('3.734 g');
    expect(button(f, 'buy.confirm')).toBeUndefined();
  });

  it('says the purchase is not available while the route is missing', async () => {
    const { f } = await quoted({ vault: { createPurchase: vi.fn().mockRejectedValue(new ApiError(501, 'route_missing')) } });
    button(f, 'buy.confirm').click();
    await settle(f);
    expect(text(f)).toContain('⟦error.notAvailable⟧');
  });

  const pay = async (s: Awaited<ReturnType<typeof quoted>>, key = 'buy.confirm') => {
    button(s.f, key).click();
    await settle(s.f);
  };

  it('a shop with no gateway says so and never opens a checkout', async () => {
    const s = await quoted({ vault: { createPurchase: vi.fn().mockRejectedValue(new ApiError(422, 'payment_not_configured')) } });
    await pay(s);
    expect(text(s.f)).toContain('⟦error.paymentNotConfigured⟧');
    expect(s.checkout.open).not.toHaveBeenCalled();
    expect(button(s.f, 'buy.confirm').disabled).toBe(true);
    expect(button(s.f, 'buy.newPrice')).toBeTruthy();
  });

  it('a gateway this app has no checkout for is not paid', async () => {
    const s = await quoted({ vault: { createPurchase: vi.fn().mockResolvedValue({ ...order, provider: 'other' }) } });
    await pay(s);
    expect(text(s.f)).toContain('⟦error.paymentsUnavailable⟧');
    expect(s.checkout.open).not.toHaveBeenCalled();
  });

  it('a moved price asks for a new one and refreshes the live rate', async () => {
    const s = await quoted({ vault: { createPurchase: vi.fn().mockRejectedValue(new ApiError(409, 'price_moved')) } });
    await pay(s);
    expect(text(s.f)).toContain('⟦error.priceMoved⟧');
    expect(button(s.f, 'buy.confirm').disabled).toBe(true);
    expect(s.api.rates).toHaveBeenCalledTimes(2);
  });

  it('retries a failed order with the same idempotency key', async () => {
    const createPurchase = vi.fn().mockRejectedValueOnce(new ApiError(502, 'gateway_unavailable')).mockResolvedValue(order);
    const s = await quoted({ vault: { createPurchase } });
    await pay(s);
    expect(text(s.f)).toContain('⟦error.gatewayDown⟧');
    t += 20_000;
    await pay(s);
    expect(createPurchase.mock.calls[1]![1]).toBe(createPurchase.mock.calls[0]![1]);
    expect(s.checkout.open.mock.calls[0]![0].timeoutSeconds).toBe(100); // the lock started with the first attempt
  });

  it('a closed checkout keeps the same order for another try', async () => {
    const open = vi.fn().mockResolvedValue({ paid: false });
    const s = await quoted({ open });
    await pay(s);
    expect(text(s.f)).toContain('⟦buy.notPaid⟧');
    expect(s.vault.confirmPurchase).not.toHaveBeenCalled();
    t += 30_000;
    await pay(s);
    expect(s.vault.createPurchase).toHaveBeenCalledTimes(1);
    expect(open.mock.calls[1]![0]).toMatchObject({ orderId: 'order_1', timeoutSeconds: 90 });
  });

  it('a payment that arrived although the checkout was closed is shown', async () => {
    const s = await quoted({ open: vi.fn().mockResolvedValue({ paid: false }), vault: { getPurchase: vi.fn().mockResolvedValue(paidOrder) } });
    await pay(s);
    expect(text(s.f)).toContain('⟦buy.paid⟧');
  });

  it('a checkout that cannot open says so', async () => {
    const s = await quoted({ open: vi.fn().mockRejectedValue(new Error('blocked')) });
    await pay(s);
    expect(text(s.f)).toContain('⟦error.checkoutFailed⟧');
    expect(button(s.f, 'buy.confirm').disabled).toBe(false);
  });

  it('never offers to pay again while a made payment is unconfirmed', async () => {
    const confirmPurchase = vi.fn().mockRejectedValueOnce(new ApiError(0, 'network')).mockResolvedValue(paidOrder);
    const s = await quoted({ vault: { confirmPurchase } });
    await pay(s);
    expect(text(s.f)).toContain('⟦buy.unconfirmed⟧');
    expect(text(s.f)).toContain('⟦error.network⟧');
    expect(button(s.f, 'buy.confirm')).toBeUndefined();
    t += 500_000; // the lock running out must not turn this into an expired price
    vi.advanceTimersByTime(500_000);
    await settle(s.f);
    expect(text(s.f)).not.toContain('⟦error.quoteExpired⟧');
    await s.f.componentInstance.pay();
    expect(s.checkout.open).toHaveBeenCalledTimes(1);
    await pay(s, 'buy.checkStatus');
    expect(confirmPurchase.mock.calls[1]).toEqual(confirmPurchase.mock.calls[0]);
    expect(text(s.f)).toContain('⟦buy.paid⟧');
  });

  it('a payment the gateway still calls pending can be checked again', async () => {
    const s = await quoted({ vault: { confirmPurchase: vi.fn().mockResolvedValue(order) } });
    await pay(s);
    expect(text(s.f)).toContain('⟦buy.processing⟧');
    expect(button(s.f, 'buy.checkStatus')).toBeTruthy();
    expectAllTranslated(s.f.nativeElement, s.seen);
  });

  for (const state of ['refund_pending', 'refunded', 'refund_failed'] as const) {
    it(`a payment the server will not credit shows ${state}`, async () => {
      const s = await quoted({ vault: { confirmPurchase: vi.fn().mockResolvedValue({ ...order, state }) } });
      await pay(s);
      expect(text(s.f)).toContain(`⟦buy.state.${state}⟧`);
      expect(text(s.f)).not.toContain('⟦buy.paid⟧');
      expectAllTranslated(s.f.nativeElement, s.seen);
    });
  }

  it('a purchase answered 410 lock_expired cannot be paid', async () => {
    const s = await quoted({ vault: { createPurchase: vi.fn().mockRejectedValue(new ApiError(410, 'lock_expired')) } });
    await pay(s);
    expect(text(s.f)).toContain('⟦error.quoteExpired⟧');
    expect(button(s.f, 'buy.confirm').disabled).toBe(true);
  });

  it('a retried order counts down only what is left of its lock', async () => {
    const createPurchase = vi.fn().mockRejectedValueOnce(new ApiError(502, 'gateway_unavailable')).mockResolvedValue(order);
    const s = await quoted({ vault: { createPurchase }, open: vi.fn().mockResolvedValue({ paid: false }) });
    await pay(s);
    t += 20_000;
    await pay(s);
    expect((s.f.nativeElement as HTMLElement).querySelector('[role=timer] strong')?.textContent).toBe('1:40');
  });

  it('a refused proof is not sent again, only the purchase is read', async () => {
    const confirmPurchase = vi.fn().mockRejectedValue(new ApiError(422, 'bad_payment_proof'));
    const s = await quoted({ vault: { confirmPurchase } });
    await pay(s);
    expect(text(s.f)).toContain('⟦error.badPaymentProof⟧');
    expect(text(s.f)).not.toContain('⟦buy.processing⟧');
    expect(text(s.f)).toContain('⟦buy.unconfirmed⟧');
    await pay(s, 'buy.checkStatus');
    expect(confirmPurchase).toHaveBeenCalledTimes(1);
    expect(s.vault.getPurchase).toHaveBeenCalledWith('p-1');
    expect(text(s.f)).toContain('⟦error.badPaymentProof⟧');
    s.vault.getPurchase.mockResolvedValue(paidOrder);
    await pay(s, 'buy.checkStatus');
    expect(text(s.f)).toContain('⟦buy.paid⟧');
  });

  it('an order whose lock ran out cannot be paid', async () => {
    const s = await quoted({ open: vi.fn().mockResolvedValue({ paid: false }) });
    await pay(s);
    t += 120_000;
    vi.advanceTimersByTime(120_000);
    await settle(s.f);
    expect(text(s.f)).toContain('⟦error.quoteExpired⟧');
    expect(button(s.f, 'buy.confirm').disabled).toBe(true);
  });

  it('every word on screen goes through the translate pipe, in every state', async () => {
    const { f, seen } = await quoted();
    expectAllTranslated(f.nativeElement, seen);
    t += 150_000;
    vi.advanceTimersByTime(150_000);
    await settle(f);
    expectAllTranslated(f.nativeElement, seen);
  });
});

describe('BuySectionComponent review fixes', () => {
  beforeEach(() => {
    t = 0;
    vi.useFakeTimers();
  });
  afterEach(() => vi.useRealTimers());

  it('market closed from the quote call shows exactly one alert', async () => {
    const rates = vi.fn().mockResolvedValueOnce(openRates).mockResolvedValue([{ metal: 'gold', available: false, reason: 'market_closed' }]);
    const { f } = setup({ api: { rates, createQuote: vi.fn().mockRejectedValue(new ApiError(503, 'market_closed')) } });
    await settle(f);
    await type(f, '#buy-amount', '5000');
    await submit(f);
    await settle(f);
    const el = f.nativeElement as HTMLElement;
    expect(el.querySelectorAll('[role=alert]').length).toBe(1);
    expect(text(f)).toContain('⟦error.marketClosed⟧');
  });

  it('a paused rate shows its own message, not market closed', async () => {
    const { f } = setup({ api: { rates: vi.fn().mockResolvedValue([{ metal: 'gold', available: false, reason: 'stale_rate' }]) } });
    await settle(f);
    expect(text(f)).toContain('⟦error.ratesPaused⟧');
    expect(text(f)).not.toContain('⟦error.marketClosed⟧');
    expect(button(f, 'buy.getPrice').disabled).toBe(true);
  });

  it('ignores a second get-price while the first is in flight', async () => {
    let release!: (v: unknown) => void;
    const createQuote = vi.fn().mockReturnValue(new Promise((r) => (release = r)));
    const { f } = setup({ api: { createQuote } });
    await settle(f);
    f.componentInstance.amountText.set('5000');
    const first = f.componentInstance.getQuote();
    await f.componentInstance.getQuote();
    expect(createQuote).toHaveBeenCalledTimes(1);
    release(quote);
    await first;
  });
});

describe('BuySectionComponent moving price', () => {
  beforeEach(() => {
    t = 0;
    vi.useFakeTimers();
  });
  afterEach(() => vi.useRealTimers());

  const priced = (final_rate_paise_g: number) => [{ metal: 'gold', available: true, final_rate_paise_g }];
  const pass = async (f: any, ms: number) => {
    await vi.advanceTimersByTimeAsync(ms);
    await settle(f);
  };
  const rateLine = (f: any) => (f.nativeElement as HTMLElement).querySelector('.cs-rate')?.textContent ?? '';

  it('the price changes while the screen is open, and typing is not disturbed', async () => {
    const rates = vi.fn().mockResolvedValueOnce(openRates).mockResolvedValue(priced(744444));
    const { f } = setup({ api: { rates } });
    await settle(f);
    await type(f, '#buy-amount', '12');
    const input = (f.nativeElement as HTMLElement).querySelector<HTMLInputElement>('#buy-amount')!;
    await pass(f, 10_000);
    expect(rateLine(f)).toContain('₹7,444.44');
    expect((f.nativeElement as HTMLElement).querySelector('#buy-amount')).toBe(input);
    expect(input.value).toBe('12');
  });

  it('a locked price does not move with the live one', async () => {
    const rates = vi.fn().mockResolvedValueOnce(openRates).mockResolvedValue(priced(744444));
    const { f } = await quoted({ api: { rates } });
    await pass(f, 10_000);
    const locked = (f.nativeElement as HTMLElement).querySelector('dl')!.textContent!;
    expect(locked).toContain('₹7,333.33');
    expect(locked).not.toContain('₹7,444.44');
  });

  it('after a lost connection the price is marked old, then recovers', async () => {
    const rates = vi.fn().mockResolvedValueOnce(openRates).mockRejectedValueOnce(new ApiError(0, 'network')).mockResolvedValue(priced(744444));
    const { f, seen } = setup({ api: { rates } });
    await settle(f);
    await pass(f, 10_000);
    expect(rateLine(f)).toContain('⟦buy.oldRate⟧');
    expect(rateLine(f)).not.toContain('⟦buy.liveRate⟧');
    expect(text(f)).toContain('⟦buy.oldRateNote⟧');
    expectAllTranslated(f.nativeElement, seen);
    await pass(f, 20_000);
    expect(rateLine(f)).toContain('⟦buy.liveRate⟧');
    expect(rateLine(f)).toContain('₹7,444.44');
    expect(text(f)).not.toContain('⟦buy.oldRateNote⟧');
  });

  it('a first load that fails says why and clears when a price arrives', async () => {
    const rates = vi.fn().mockRejectedValueOnce(new ApiError(0, 'network')).mockResolvedValue(openRates);
    const { f } = setup({ api: { rates } });
    await settle(f);
    expect(text(f)).toContain('⟦error.network⟧');
    await pass(f, 20_000);
    expect(text(f)).not.toContain('⟦error.network⟧');
    expect(rateLine(f)).toContain('₹7,333.33');
  });

  it('a market that closes takes the price off the screen', async () => {
    const rates = vi.fn().mockResolvedValueOnce(openRates).mockResolvedValue([{ metal: 'gold', available: false, reason: 'market_closed' }]);
    const { f } = setup({ api: { rates } });
    await settle(f);
    await pass(f, 10_000);
    expect(rateLine(f)).toBe('');
    expect(text(f)).toContain('⟦error.marketClosed⟧');
  });

  it('stops asking once the screen is gone', async () => {
    const { f, api } = setup();
    await settle(f);
    f.destroy();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(api.rates).toHaveBeenCalledTimes(1);
  });

  it('asks nothing during server rendering', async () => {
    TestBed.overrideProvider(PLATFORM_ID, { useValue: 'server' });
    const { f, api } = setup();
    await settle(f);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(api.rates).not.toHaveBeenCalled();
  });
});
