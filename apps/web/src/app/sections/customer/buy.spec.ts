import { TestBed } from '@angular/core/testing';
import { BuySection } from '@digigold/config-schema';
import { ApiClient } from '../../api/api-client';
import { ApiError } from '../../api/api-error';
import { Quote } from '../../api/types';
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
const openRates = [{ metal: 'gold', available: true, final_rate_paise_g: 733333 }];

let t = 0;
function setup(over: { api?: Partial<Record<string, any>>; vault?: Partial<Record<string, any>> } = {}) {
  const seen = new Set<string>();
  const api = { rates: vi.fn().mockResolvedValue(openRates), createQuote: vi.fn().mockResolvedValue(quote), ...over.api };
  const vault = { purchase: vi.fn().mockResolvedValue({ balance: { gold_mg: 3734, silver_mg: 0 } }), ...over.vault };
  TestBed.configureTestingModule({
    providers: [
      { provide: ApiClient, useValue: api },
      { provide: VAULT_API, useValue: vault },
      { provide: NOW, useValue: () => t },
      markedTranslation(seen),
    ],
  });
  const f = TestBed.createComponent(BuySectionComponent);
  f.componentRef.setInput('section', section);
  return { f, api, vault, seen };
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
    await f.componentInstance.confirm();
    expect(vault.purchase).not.toHaveBeenCalled();
    expect(button(f, 'buy.newPrice')).toBeTruthy();
    button(f, 'buy.newPrice').click();
    await settle(f);
    expect(f.nativeElement.querySelector('#buy-amount')).not.toBeNull();
  });

  it('expired quote reported by the server on confirm', async () => {
    const { f } = await quoted({ vault: { purchase: vi.fn().mockRejectedValue(new ApiError(410, 'quote_expired')) } });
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

  it('confirms the exact quote with one idempotency key, then shows the new balance', async () => {
    const { f, vault } = await quoted();
    button(f, 'buy.confirm').click();
    await settle(f);
    expect(vault.purchase).toHaveBeenCalledTimes(1);
    const [q, key] = vault.purchase.mock.calls[0];
    expect(q).toBe(quote);
    expect(key).toMatch(/^[0-9a-f-]{36}$/);
    expect(text(f)).toContain('3.734 g');
  });

  it('says the purchase is not available while the route is missing', async () => {
    const { f } = await quoted({ vault: { purchase: vi.fn().mockRejectedValue(new ApiError(501, 'route_missing')) } });
    button(f, 'buy.confirm').click();
    await settle(f);
    expect(text(f)).toContain('⟦error.notAvailable⟧');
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
