import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { BalanceSection, PassbookSection, SipSection } from '@digigold/config-schema';
import { ApiError } from '../../api/api-error';
import { UnavailableVaultApi, VAULT_API } from '../../api/vault-api';
import { CustomerExtraApi } from '../../customer-extra/customer-extra-api';
import { BalanceSectionComponent } from './balance.component';
import { PassbookSectionComponent } from './passbook.component';
import { SipSectionComponent } from './sip.component';
import { expectAllTranslated, markedTranslation, settle } from '../../../testing/dom';

const balanceSec: BalanceSection = { type: 'balance', variant: 'card', props: { titleKey: 'balance.title' } };
const passSec: PassbookSection = { type: 'passbook', variant: 'list', props: { titleKey: 'passbook.title' } };
const sipSec: SipSection = { type: 'sip', variant: 'card', props: { titleKey: 'sip.title', metals: ['silver', 'gold'] } };

function make<T>(cmp: new () => T, section: unknown, vault: object) {
  const seen = new Set<string>();
  TestBed.configureTestingModule({ providers: [{ provide: VAULT_API, useValue: vault }, markedTranslation(seen)] });
  const f = TestBed.createComponent(cmp);
  f.componentRef.setInput('section', section);
  return { f, seen };
}

describe('balance', () => {
  it('formats server milligrams', async () => {
    const { f, seen } = make(BalanceSectionComponent, balanceSec, { balance: async () => ({ gold_mg: 12345, silver_mg: 0 }) });
    const el = await settle(f);
    expect(el.textContent).toContain('12.345 g');
    expect(el.textContent).toContain('0.000 g');
    expectAllTranslated(el, seen);
  });

  it('says not available while the route is missing', async () => {
    const { f, seen } = make(BalanceSectionComponent, balanceSec, new UnavailableVaultApi());
    const el = await settle(f);
    expect(el.textContent).toContain('⟦error.notAvailable⟧');
    expectAllTranslated(el, seen);
  });

  it('a signed-out answer shows the sign in message', async () => {
    const { f } = make(BalanceSectionComponent, balanceSec, { balance: () => Promise.reject(new ApiError(401, 'unauthorized')) });
    expect((await settle(f)).textContent).toContain('⟦error.signedOut⟧');
  });
});

describe('passbook', () => {
  const rows = [
    { uuid: 'a', kind: 'buy_counter', metal: 'gold', quantity_mg: 1500, amount_paise: 1050000, created_at: '2026-01-02T20:00:00Z' },
    { uuid: 'b', kind: 'brand_new_kind', metal: 'silver', quantity_mg: 20, created_at: '2026-01-03T05:00:00Z' },
  ];

  it('lists entries, with a neutral label for kinds it does not know', async () => {
    const { f, seen } = make(PassbookSectionComponent, passSec, { passbook: async () => rows });
    const el = await settle(f);
    expect(el.querySelectorAll('tbody tr').length).toBe(2);
    expect(el.textContent).toContain('⟦passbook.kind.buy_counter⟧');
    expect(el.textContent).toContain('⟦passbook.kind.other⟧');
    expect(el.textContent).toContain('₹10,500.00');
    expect(el.querySelectorAll('th[scope=col]').length).toBe(5);
    expectAllTranslated(el, seen);
  });

  it('shows dates in IST', async () => {
    const { f } = make(PassbookSectionComponent, passSec, { passbook: async () => rows });
    const el = await settle(f);
    // 2026-01-02T20:00Z is already 3 January in India.
    expect(el.querySelector('time')?.textContent).toContain('03');
  });

  it('empty and missing-route states', async () => {
    const empty = make(PassbookSectionComponent, passSec, { passbook: async () => [] });
    expect((await settle(empty.f)).textContent).toContain('⟦passbook.empty⟧');
    TestBed.resetTestingModule();
    const gone = make(PassbookSectionComponent, passSec, new UnavailableVaultApi());
    expect((await settle(gone.f)).textContent).toContain('⟦error.notAvailable⟧');
  });
});

describe('sip', () => {
  it('lists plans and creates one in paise with an idempotency key', async () => {
    const createSip = vi.fn().mockResolvedValue({ uuid: 's2', metal: 'silver', amount_paise: 10000, frequency: 'daily', run_time: '10:00', status: 'active' });
    const { f, seen } = make(SipSectionComponent, sipSec, {
      sips: async () => [{ uuid: 's1', metal: 'gold', amount_paise: 50000, frequency: 'daily', run_time: '10:00', status: 'paused' }],
      createSip,
    });
    const el = await settle(f);
    expect(el.textContent).toContain('₹500.00');
    expect(el.textContent).toContain('⟦sip.status.paused⟧');
    const input = el.querySelector<HTMLInputElement>('#sip-amount')!;
    input.value = '100';
    input.dispatchEvent(new Event('input'));
    el.querySelector('form')!.dispatchEvent(new Event('submit'));
    await settle(f);
    expect(createSip.mock.calls[0][0]).toEqual({ metal: 'silver', amount_paise: 10000, frequency: 'daily', run_time: '10:00' });
    expect(createSip.mock.calls[0][1]).toMatch(/^[0-9a-f-]{36}$/);
    expect(el.querySelectorAll('.cs-list li').length).toBe(2);
    expectAllTranslated(el, seen);
  });

  it('missing route: says so and does not pretend to create', async () => {
    const { f } = make(SipSectionComponent, sipSec, new UnavailableVaultApi());
    const el = await settle(f);
    expect(el.textContent).toContain('⟦error.notAvailable⟧');
    const input = el.querySelector<HTMLInputElement>('#sip-amount')!;
    input.value = '100';
    input.dispatchEvent(new Event('input'));
    el.querySelector('form')!.dispatchEvent(new Event('submit'));
    await settle(f);
    expect(el.querySelectorAll('[role=alert]').length).toBeGreaterThan(0);
    expect(el.querySelectorAll('.cs-list li').length).toBe(0);
  });
});

describe('sip review fixes', () => {
  const typeAmount = (el: HTMLElement, v: string) => {
    const i = el.querySelector<HTMLInputElement>('#sip-amount')!;
    i.value = v;
    i.dispatchEvent(new Event('input'));
  };
  const send = (el: HTMLElement) => el.querySelector('form')!.dispatchEvent(new Event('submit'));

  it('shows a loading indicator while the plans are pending', async () => {
    const { f, seen } = make(SipSectionComponent, sipSec, { sips: () => new Promise(() => {}) });
    const el = await settle(f);
    expect(el.querySelector('[role=status]')?.textContent).toBe('⟦common.loading⟧');
    expectAllTranslated(el, seen);
  });

  it('a retry of the same request reuses the key; a changed request gets a new one', async () => {
    const createSip = vi
      .fn()
      .mockRejectedValueOnce(new ApiError(422, 'below_minimum'))
      .mockRejectedValueOnce(new ApiError(0, 'network'))
      .mockResolvedValue({ uuid: 's', metal: 'silver', amount_paise: 30000, status: 'active' });
    const { f } = make(SipSectionComponent, sipSec, { sips: async () => [], createSip });
    const el = await settle(f);
    typeAmount(el, '1');
    send(el);
    await settle(f);
    typeAmount(el, '300');
    send(el);
    await settle(f);
    send(el);
    await settle(f);
    const keys = createSip.mock.calls.map((c) => c[1]);
    expect(keys[1]).not.toBe(keys[0]);
    expect(keys[2]).toBe(keys[1]);
  });

  it('ignores a second create while the first is in flight', async () => {
    let release!: (v: unknown) => void;
    const createSip = vi.fn().mockReturnValue(new Promise((r) => (release = r)));
    const { f } = make(SipSectionComponent, sipSec, { sips: async () => [], createSip });
    await settle(f);
    f.componentInstance.amountText.set('100');
    const first = f.componentInstance.create();
    await f.componentInstance.create();
    expect(createSip).toHaveBeenCalledTimes(1);
    release({ uuid: 's', metal: 'silver', amount_paise: 10000, status: 'active' });
    await first;
  });
});

describe('sip changes', () => {
  const plan = { uuid: 's1', metal: 'gold', amount_paise: 50000, frequency: 'daily', run_time: '10:00', status: 'active' };
  const press = async (el: HTMLElement, f: Parameters<typeof settle>[0], label: string) => {
    [...el.querySelectorAll<HTMLButtonElement>('.cs-list button')].find((b) => b.textContent?.includes(label))!.click();
    await settle(f);
  };

  it('pauses, resumes, and cancels only after a second press', async () => {
    const pauseSip = vi.fn().mockResolvedValue({ ...plan, status: 'paused' });
    const resumeSip = vi.fn().mockResolvedValue(plan);
    const cancelSip = vi.fn().mockResolvedValue({ ...plan, status: 'cancelled' });
    const { f, seen } = make(SipSectionComponent, sipSec, { sips: async () => [plan], pauseSip, resumeSip, cancelSip });
    const el = await settle(f);
    await press(el, f, 'sip.pause');
    expect(el.textContent).toContain('⟦sip.status.paused⟧');
    await press(el, f, 'sip.resume');
    expect(el.textContent).toContain('⟦sip.status.active⟧');
    await press(el, f, 'sip.cancel');
    expect(cancelSip).not.toHaveBeenCalled();
    expectAllTranslated(el, seen);
    await press(el, f, 'sip.confirmCancel');
    expect(cancelSip).toHaveBeenCalledWith('s1');
    expect(el.querySelectorAll('.cs-list button').length).toBe(0);
  });

  it('says so when a change fails', async () => {
    const pauseSip = vi.fn().mockRejectedValue(new ApiError(0, 'network'));
    const { f } = make(SipSectionComponent, sipSec, { sips: async () => [plan], pauseSip });
    const el = await settle(f);
    await press(el, f, 'sip.pause');
    expect(el.textContent).toContain('⟦error.network⟧');
    expect(el.textContent).toContain('⟦sip.status.active⟧');
  });
});

describe('sip schedule', () => {
  const choose = async (el: HTMLElement, f: Parameters<typeof settle>[0], id: string, value: string) => {
    const s = el.querySelector<HTMLSelectElement>(id)!;
    s.value = value;
    s.dispatchEvent(new Event('change'));
    await settle(f);
  };
  const start = async (el: HTMLElement, f: Parameters<typeof settle>[0]) => {
    const i = el.querySelector<HTMLInputElement>('#sip-amount')!;
    i.value = '100';
    i.dispatchEvent(new Event('input'));
    el.querySelector('form')!.dispatchEvent(new Event('submit'));
    await settle(f);
  };
  const open = async (createSip = vi.fn().mockReturnValue(new Promise(() => {}))) => {
    const made = make(SipSectionComponent, sipSec, { sips: async () => [], createSip });
    return { ...made, el: await settle(made.f), createSip };
  };

  it('shows a day field only when the frequency needs one', async () => {
    const { f, el, seen } = await open();
    const shown = () => [!!el.querySelector('#sip-weekday'), !!el.querySelector('#sip-day')];
    expect(shown()).toEqual([false, false]);
    await choose(el, f, '#sip-frequency', 'weekly');
    expect(shown()).toEqual([true, false]);
    expect(el.querySelectorAll('#sip-weekday option').length).toBe(5);
    await choose(el, f, '#sip-frequency', 'monthly');
    expect(shown()).toEqual([false, true]);
    expect(el.querySelectorAll('#sip-day option').length).toBe(28);
    expectAllTranslated(el, seen);
  });

  it('a weekly plan sends its weekday and no day of the month', async () => {
    const { f, el, createSip } = await open();
    await choose(el, f, '#sip-frequency', 'monthly');
    await choose(el, f, '#sip-day', '20');
    await choose(el, f, '#sip-frequency', 'weekly');
    await choose(el, f, '#sip-weekday', '4');
    await start(el, f);
    expect(createSip.mock.calls[0][0]).toStrictEqual({ metal: 'silver', amount_paise: 10000, frequency: 'weekly', run_time: '10:00', day_of_week: 4 });
  });

  it('a monthly plan sends its day of the month and no weekday', async () => {
    const { f, el, createSip } = await open();
    await choose(el, f, '#sip-frequency', 'monthly');
    await choose(el, f, '#sip-day', '28');
    await start(el, f);
    expect(createSip.mock.calls[0][0]).toStrictEqual({ metal: 'silver', amount_paise: 10000, frequency: 'monthly', run_time: '10:00', day_of_month: 28 });
  });

  it('shows the first debit and its time before the customer confirms', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2026-12-25T12:00:00+05:30'));
    const { f, el } = await open();
    const first = () => el.querySelector('.cs-first-debit')!.textContent!;
    expect(first()).toMatch(/Mon, 28 Dec,? 2026, 10:00/);
    await choose(el, f, '#sip-frequency', 'monthly');
    await choose(el, f, '#sip-day', '15');
    expect(first()).toMatch(/Fri, 15 Jan,? 2027, 10:00/);
    vi.restoreAllMocks();
  });

  it('a changed schedule is a new request with a new key', async () => {
    const createSip = vi.fn().mockRejectedValue(new ApiError(0, 'network'));
    const { f, el } = await open(createSip);
    await start(el, f);
    await choose(el, f, '#sip-frequency', 'weekly');
    el.querySelector('form')!.dispatchEvent(new Event('submit'));
    await settle(f);
    expect(createSip.mock.calls[1][1]).not.toBe(createSip.mock.calls[0][1]);
  });

  it('lists frequency, day and next debit', async () => {
    const base = { metal: 'gold', amount_paise: 50000, run_time: '10:00', status: 'active' };
    const { f, seen } = make(SipSectionComponent, sipSec, {
      sips: async () => [
        { ...base, uuid: 'w', frequency: 'weekly', day_of_week: 3, next_run_at: '2026-12-30T04:30:00Z' },
        { ...base, uuid: 'm', frequency: 'monthly', day_of_month: 5, next_run_at: '2027-01-05T04:30:00Z' },
      ],
    });
    const [weekly, monthly] = [...(await settle(f)).querySelectorAll('.cs-list li')].map((li) => li.textContent!);
    expect(weekly).toContain('⟦sip.frequency.weekly⟧');
    expect(weekly).toContain('⟦sip.weekday.3⟧');
    expect(weekly).toMatch(/30 Dec,? 2026, 10:00/);
    expect(monthly).toContain('⟦sip.frequency.monthly⟧');
    expect(monthly).toContain('⟦sip.onDay⟧ 5');
    expect(monthly).toMatch(/5 Jan,? 2027, 10:00/);
    expectAllTranslated(f.nativeElement, seen);
  });
});

describe('passbook invoices', () => {
  const at = '2026-01-02T05:00:00Z';
  const rows = [
    { uuid: 'e1', kind: 'sip_buy', metal: 'gold', quantity_mg: 10, amount_paise: 100, created_at: at, transaction_uuid: 't1' },
    { uuid: 'e2', kind: 'withdrawal', metal: 'gold', quantity_mg: -5, amount_paise: -50, created_at: at },
  ];

  function open(issueInvoice: unknown) {
    const seen = new Set<string>();
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: VAULT_API, useValue: { passbook: async () => rows } },
        { provide: CustomerExtraApi, useValue: { issueInvoice } },
        markedTranslation(seen),
      ],
    });
    const f = TestBed.createComponent(PassbookSectionComponent);
    f.componentRef.setInput('section', passSec);
    return { f, seen };
  }

  it('offers the invoice on purchases only and links to it once made', async () => {
    const issue = vi.fn().mockResolvedValue({ number: '2526/000001' });
    const { f, seen } = open(issue);
    const el = await settle(f);
    expect(el.querySelectorAll('button.get-invoice').length).toBe(1);
    const ask = el.querySelector<HTMLButtonElement>('button.get-invoice')!;
    ask.click();
    ask.click();
    await settle(f);
    expect(issue).toHaveBeenCalledExactlyOnceWith('t1');
    const link = el.querySelector('tbody tr a')!;
    expect(link.textContent).toContain('2526/000001');
    expect(link.getAttribute('href')).toBe('/invoices');
    expect(el.querySelector('button.get-invoice')).toBeNull();
    expectAllTranslated(el, seen);
  });

  it('says why no invoice was made and lets the customer try again', async () => {
    const { f } = open(vi.fn().mockRejectedValue(new ApiError(409, 'invoice_not_configured')));
    const el = await settle(f);
    el.querySelector<HTMLButtonElement>('button.get-invoice')!.click();
    await settle(f);
    expect(el.querySelector('tbody tr [role=alert]')!.textContent).toContain('⟦error.invoiceNotConfigured⟧');
    expect(el.querySelector<HTMLButtonElement>('button.get-invoice')!.disabled).toBe(false);
  });

  it('tells a customer without a name to add it before asking for an invoice', async () => {
    const { f } = open(vi.fn().mockRejectedValue(new ApiError(409, 'profile_incomplete')));
    const el = await settle(f);
    el.querySelector<HTMLButtonElement>('button.get-invoice')!.click();
    await settle(f);
    expect(el.querySelector('tbody tr [role=alert]')!.textContent).toContain('⟦error.profileIncomplete⟧');
  });
});

describe('passbook pages', () => {
  const row = (i: number) => ({ uuid: `e${i}`, kind: 'sip_buy', metal: 'gold', quantity_mg: 1, amount_paise: 1, created_at: '2026-01-02T05:00:00Z' });

  it('asks for older entries after a full page', async () => {
    const passbook = vi.fn().mockResolvedValueOnce(Array.from({ length: 50 }, (_, i) => row(i))).mockResolvedValue([row(50)]);
    const { f } = make(PassbookSectionComponent, passSec, { passbook });
    const el = await settle(f);
    el.querySelector('button')!.click();
    await settle(f);
    expect(passbook).toHaveBeenLastCalledWith('e49');
    expect(el.querySelectorAll('tbody tr').length).toBe(51);
    expect(el.querySelector('button')).toBeNull();
  });
});
