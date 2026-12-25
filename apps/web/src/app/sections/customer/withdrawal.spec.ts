import { TestBed } from '@angular/core/testing';
import { WithdrawalSection } from '@digigold/config-schema';
import { ApiClient } from '../../api/api-client';
import { ApiError } from '../../api/api-error';
import { CustomerAuthService } from '../../auth/customer-auth.service';
import { NOW } from '../../core/clock';
import { WithdrawalSectionComponent } from './withdrawal.component';
import { expectAllTranslated, markedTranslation, settle } from '../../../testing/dom';

const section: WithdrawalSection = {
  type: 'withdrawal', variant: 'steps',
  props: { titleKey: 'withdrawal.title', metals: ['silver', 'gold'], payoutTypes: ['coin', 'cash'] },
};
const created = {
  uuid: 'w1', status: 'requested', customer_uuid: 'c1', metal: 'silver', quantity_mg: 2500, payout_type: 'coin',
  created_at: '2026-01-01T10:00:00Z', expires_at: '2026-01-01T10:30:00Z', otp: '482913',
};
let t = 0;

function setup(createWithdrawal = vi.fn().mockResolvedValue(created)) {
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [{ provide: ApiClient, useValue: { createWithdrawal } }, { provide: NOW, useValue: () => t }, markedTranslation(seen)],
  });
  const f = TestBed.createComponent(WithdrawalSectionComponent);
  f.componentRef.setInput('section', section);
  return { f, createWithdrawal, seen, el: f.nativeElement as HTMLElement };
}
async function fill(f: any, grams: string) {
  const el = (f.nativeElement as HTMLElement).querySelector<HTMLInputElement>('#wd-qty')!;
  el.value = grams;
  el.dispatchEvent(new Event('input'));
  (f.nativeElement as HTMLElement).querySelector('form')!.dispatchEvent(new Event('submit'));
  await settle(f);
}

async function resubmit(f: any) {
  (f.nativeElement as HTMLElement).querySelector('form')!.dispatchEvent(new Event('submit'));
  await settle(f);
}

describe('WithdrawalSectionComponent', () => {
  beforeEach(() => {
    t = 0;
    vi.useFakeTimers();
  });
  afterEach(() => vi.useRealTimers());

  it('uses the first metal and payout the tenant offers and sends milligrams', async () => {
    const { f, createWithdrawal } = setup();
    await settle(f);
    await fill(f, '2.5');
    expect(createWithdrawal.mock.calls[0][0]).toEqual({ metal: 'silver', quantity_mg: 2500, payout_type: 'coin' });
  });

  it('shows the one time code with a validity countdown', async () => {
    const { f, el, seen } = setup();
    await settle(f);
    await fill(f, '2.5');
    expect(el.querySelector('.cs-otp')?.textContent).toBe('482913');
    expect(el.querySelector('[role=timer] strong')?.textContent).toBe('30:00');
    expectAllTranslated(el, seen);
  });

  it('keeps the idempotency key on a retry and changes it when the request changes', async () => {
    const fail = vi.fn().mockRejectedValueOnce(new ApiError(0, 'network')).mockResolvedValue(created);
    const { f } = setup(fail);
    await settle(f);
    await fill(f, '2.5');
    await resubmit(f);
    expect(fail.mock.calls[0][1]).toBe(fail.mock.calls[1][1]);
    f.componentInstance.reset();
    f.detectChanges();
    await fill(f, '3');
    expect(fail.mock.calls[2][1]).not.toBe(fail.mock.calls[0][1]);
  });

  it('code expired state', async () => {
    const { f, el } = setup();
    await settle(f);
    await fill(f, '2.5');
    t += 1_800_000;
    vi.advanceTimersByTime(1_800_000);
    await settle(f);
    expect(el.textContent).toContain('⟦error.codeExpired⟧');
    expect(el.querySelector('[role=alert]')).not.toBeNull();
  });

  for (const [status, code, key] of [
    [429, 'otp_locked', 'error.otpLocked'],
    [429, 'rate_limited', 'error.rateLimited'],
    [422, 'insufficient_balance', 'error.insufficientBalance'],
  ] as const) {
    it(`${code} shows ${key}`, async () => {
      const { f, el, seen } = setup(vi.fn().mockRejectedValue(new ApiError(status, code)));
      await settle(f);
      await fill(f, '2.5');
      expect(el.textContent).toContain(`⟦${key}⟧`);
      expect(el.querySelector('[role=alert]')).not.toBeNull();
      expectAllTranslated(el, seen);
    });
  }

  it('rejects a bad quantity locally', async () => {
    const { f, el, createWithdrawal } = setup();
    await settle(f);
    await fill(f, '0');
    expect(el.textContent).toContain('⟦error.invalidQuantity⟧');
    expect(createWithdrawal).not.toHaveBeenCalled();
  });
});

describe('WithdrawalSectionComponent review fixes', () => {
  beforeEach(() => {
    t = 0;
    vi.useFakeTimers();
  });
  afterEach(() => vi.useRealTimers());

  it('after a reset the form shows and submits the first metal and payout again', async () => {
    const { f, el, createWithdrawal } = setup();
    await settle(f);
    const pick = (id: string, v: string) => {
      const s = el.querySelector<HTMLSelectElement>(id)!;
      s.value = v;
      s.dispatchEvent(new Event('change'));
    };
    pick('#wd-metal', 'gold');
    pick('#wd-payout', 'cash');
    await fill(f, '2.5');
    expect(createWithdrawal.mock.calls[0][0]).toMatchObject({ metal: 'gold', payout_type: 'cash' });
    f.componentInstance.reset();
    await settle(f);
    expect(el.querySelector<HTMLSelectElement>('#wd-metal')!.value).toBe('silver');
    expect(el.querySelector<HTMLSelectElement>('#wd-payout')!.value).toBe('coin');
    await fill(f, '1');
    expect(createWithdrawal.mock.calls[1][0]).toMatchObject({ metal: 'silver', payout_type: 'coin' });
  });

  it('ignores a second submit while the first is in flight', async () => {
    let release!: (v: unknown) => void;
    const { f, createWithdrawal } = setup(vi.fn().mockReturnValue(new Promise((r) => (release = r))));
    await settle(f);
    f.componentInstance.gramsText.set('2.5');
    const first = f.componentInstance.submit();
    await f.componentInstance.submit();
    expect(createWithdrawal).toHaveBeenCalledTimes(1);
    release(created);
    await first;
  });
});

describe('WithdrawalSectionComponent under review', () => {
  const held = { ...created, on_hold: true };
  const mount = (api: object, signedIn: boolean) => {
    const seen = new Set<string>();
    TestBed.configureTestingModule({
      providers: [
        { provide: ApiClient, useValue: api },
        { provide: CustomerAuthService, useValue: { signedIn: () => signedIn } },
        { provide: NOW, useValue: () => 0 },
        markedTranslation(seen),
      ],
    });
    const f = TestBed.createComponent(WithdrawalSectionComponent);
    f.componentRef.setInput('section', section);
    return { f, seen, el: f.nativeElement as HTMLElement };
  };

  it('a held request says it is under review and shows no code', async () => {
    const { f, el, seen } = mount({ createWithdrawal: vi.fn().mockResolvedValue(held) }, false);
    await settle(f);
    await fill(f, '2.5');
    expect(el.textContent).toContain('⟦withdrawal.underReview⟧');
    expect(el.querySelector('.cs-otp')).toBeNull();
    expect(el.querySelector('[role=timer]')).toBeNull();
    expectAllTranslated(el, seen);
  });

  it('lists only the requests still under review on opening the screen', async () => {
    const listWithdrawals = vi.fn().mockResolvedValue([held, { ...created, uuid: 'w2', on_hold: false }]);
    const { f, el, seen } = mount({ listWithdrawals }, true);
    await settle(f);
    expect(el.textContent).toContain('⟦withdrawal.underReviewTitle⟧');
    expect(el.querySelectorAll('.cs-held li').length).toBe(1);
    expectAllTranslated(el, seen);
  });
});
