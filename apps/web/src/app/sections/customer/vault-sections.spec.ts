import { TestBed } from '@angular/core/testing';
import { BalanceSection, PassbookSection, SipSection } from '@digigold/config-schema';
import { ApiError } from '../../api/api-error';
import { UnavailableVaultApi, VAULT_API } from '../../api/vault-api';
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
    const createSip = vi.fn().mockResolvedValue({ uuid: 's2', metal: 'silver', amount_paise: 10000, status: 'active' });
    const { f, seen } = make(SipSectionComponent, sipSec, {
      sips: async () => [{ uuid: 's1', metal: 'gold', amount_paise: 50000, status: 'paused' }],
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
    expect(createSip.mock.calls[0][0]).toEqual({ metal: 'silver', amount_paise: 10000 });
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
