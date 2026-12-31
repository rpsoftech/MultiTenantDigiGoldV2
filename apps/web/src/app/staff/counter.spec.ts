import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Type } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiError } from '../api/api-error';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { CounterApi } from './counter-api';
import { CounterCreditComponent } from './counter-credit.component';
import { CounterQueueComponent } from './counter-queue.component';
import { CounterCredit, CustomerMatch, QueueItem } from './counter-types';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

const session = () =>
  TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });

const credit = (over: Partial<CounterCredit> = {}): CounterCredit => ({
  uuid: 'c1', status: 'pending', customer_uuid: 'u1', metal: 'gold', amount_paise: 600000, discount_paise: 10000,
  payable_paise: 590000, quantity_mg: 812, rate_paise_g: 738900, expires_at: '2026-12-23T10:00:00Z',
  created_at: '2026-12-23T09:58:00Z', ...over,
});
const item = (over: Partial<QueueItem> = {}): QueueItem => ({
  uuid: 'w1', status: 'accepted', metal: 'gold', quantity_mg: 4000, payout_type: 'coin', customer_uuid: 'u1',
  customer_name: 'Asha', customer_phone: '+910000000000', created_at: '2026-12-23T09:00:00Z',
  expires_at: '2026-12-24T09:00:00Z', on_hold: false, ...over,
});

function setup<T>(component: Type<T>, api: object, signedIn = true) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [
      provideRouter([]), { provide: CounterApi, useValue: api }, { provide: StaffApi, useValue: {} },
      markedTranslation(seen),
    ],
  });
  if (signedIn) session();
  const nav = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const f = TestBed.createComponent(component);
  return { f, el: f.nativeElement as HTMLElement, seen, nav };
}

const q = <E extends Element = HTMLElement>(el: Element, sel: string) => el.querySelector<E & HTMLElement>(sel)!;
const type = (el: Element, sel: string, v: string) => {
  const i = q<HTMLInputElement>(el, sel);
  i.value = v;
  i.dispatchEvent(new Event('input'));
};
const submit = (form: Element) => form.dispatchEvent(new Event('submit'));
const match = (over: Partial<CustomerMatch> = {}): CustomerMatch => ({
  uuid: 'u1', name_masked: 'A***', phone_masked: '******3210', kyc_tier: 'none', ...over,
});
/** Searches for a number on the credit screen, as staff do before a credit. */
const find = async (f: Parameters<typeof settle>[0], el: Element, phone = '9876543210') => {
  type(el, '#cc-phone', phone);
  submit(q(el, 'form.search'));
  await settle(f);
};
/** Ids and names are the shop's own data: they are marked, and left out of the translation check. */
const translated = (el: HTMLElement, seen: Set<string>) => {
  const copy = el.cloneNode(true) as HTMLElement;
  copy.querySelectorAll('[data-value]').forEach((n) => n.remove());
  expectAllTranslated(copy, seen);
};

describe('counter desk routing', () => {
  it('has a browser rendered route for each screen, reachable after sign in', () => {
    for (const path of ['admin/counter', 'admin/withdrawals']) {
      expect(routes.some((r) => r.path === path)).toBe(true);
      expect(serverRoutes.find((r) => r.path === path)?.renderMode).toBeDefined();
      expect(serverRoutes.findIndex((r) => r.path === path)).toBeLessThan(serverRoutes.findIndex((r) => r.path === '**'));
      // The sign in screen only returns to paths of this shape.
      expect('/' + path).toMatch(/^\/admin\/[a-z-]+$/);
    }
  });

  it('sends a signed out visitor to the staff sign in, and asks for nothing', async () => {
    const api = { queue: vi.fn() };
    const { f, nav } = setup(CounterQueueComponent, api, false);
    await settle(f);
    expect(nav).toHaveBeenCalledWith(['/admin/login'], { queryParams: { return: '/admin/withdrawals' } });
    expect(api.queue).not.toHaveBeenCalled();
  });
});

describe('CounterApi', () => {
  function http() {
    sessionStorage.clear();
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    session();
    return { api: TestBed.inject(CounterApi), http: TestBed.inject(HttpTestingController) };
  }

  it('calls the routes of the contract, with a key on every write', async () => {
    const { api, http: h } = http();
    const calls: [() => Promise<unknown>, string, string, unknown][] = [
      [() => api.createCredit({ customer_uuid: 'u', metal: 'gold', amount_paise: 1, discount_paise: 0 }), 'POST',
        '/v1/counter/credits', { customer_uuid: 'u', metal: 'gold', amount_paise: 1, discount_paise: 0 }],
      [() => api.credit('c1'), 'GET', '/v1/counter/credits/c1', null],
      [() => api.confirmCredit('c1', '123456'), 'POST', '/v1/counter/credits/c1/confirm', { otp: '123456' }],
      [() => api.cancelCredit('c1'), 'POST', '/v1/counter/credits/c1/cancel', null],
      [() => api.queue(), 'GET', '/v1/admin/withdrawals', null],
      [() => api.accept('w1'), 'POST', '/v1/withdrawals/w1/accept', null],
      [() => api.complete('w1', '123456', 'n'), 'POST', '/v1/withdrawals/w1/complete', { otp: '123456', note: 'n' }],
      [() => api.reject('w1', 'r'), 'POST', '/v1/withdrawals/w1/reject', { reason: 'r' }],
    ];
    for (const [call, method, url, body] of calls) {
      const done = call();
      const req = h.expectOne(url);
      expect(req.request.method).toBe(method);
      expect(req.request.body).toEqual(body);
      expect(req.request.headers.get('Authorization')).toBe('Bearer a');
      expect(req.request.headers.has('Idempotency-Key')).toBe(method === 'POST');
      req.flush({});
      await done;
    }
  });

  it('adds a walk-in customer in two steps, with the number and the code in the body', async () => {
    const { api, http: h } = http();
    const body = { phone: '9876543210', first_name: 'Asha', last_name: '' };
    for (const [call, url, sent] of [
      [() => api.addCustomer(body), '/v1/counter/customers', body],
      [() => api.confirmCustomer('r1', '123456'), '/v1/counter/customers/r1/confirm', { otp: '123456' }],
    ] as const) {
      const done = call();
      const req = h.expectOne(url);
      expect(req.request.method).toBe('POST');
      expect(req.request.body).toEqual(sent);
      expect(req.request.headers.get('Authorization')).toBe('Bearer a');
      req.flush({});
      await done;
    }
  });

  it('searches by phone in the body, never in the address', async () => {
    const { api, http: h } = http();
    const done = api.searchCustomer('9876543210');
    const req = h.expectOne('/v1/admin/customers/search');
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({ phone: '9876543210' });
    expect(req.request.headers.get('Authorization')).toBe('Bearer a');
    req.flush({});
    await done;
  });

  it('drops the key after a refusal and after sign out, and keeps it when the outcome is unknown', async () => {
    const { api, http: h } = http();
    const send = async (status: number) => {
      const done = api.confirmCredit('c1', '123456');
      const req = h.expectOne('/v1/counter/credits/c1/confirm');
      const key = req.request.headers.get('Idempotency-Key');
      req.flush({}, { status, statusText: 'x' });
      await done.catch(() => undefined);
      return key;
    };
    const unknown = await send(500);
    expect(await send(422)).toBe(unknown);
    const afterRefusal = await send(503);
    expect(afterRefusal).not.toBe(unknown);
    TestBed.inject(StaffAuthService).clear();
    TestBed.tick();
    session();
    TestBed.tick();
    expect(await send(503)).not.toBe(afterRefusal);
  });

  it('forgets the earlier attempts on a request once it is closed', async () => {
    const { api, http: h } = http();
    const send = async (call: Promise<unknown>, url: string, status: number) => {
      const req = h.expectOne(url);
      const key = req.request.headers.get('Idempotency-Key');
      req.flush({}, { status, statusText: 'x' });
      await call.catch(() => undefined);
      return key;
    };
    const url = '/v1/withdrawals/w1/complete';
    const lost = await send(api.complete('w1', '123456', ''), url, 500);
    await send(api.reject('w1', ''), '/v1/withdrawals/w1/reject', 200);
    expect(await send(api.complete('w1', '123456', ''), url, 500)).not.toBe(lost);
  });

  it('forgets the earlier attempts on a request when a refusal says it is closed', async () => {
    const { api, http: h } = http();
    const url = '/v1/withdrawals/w1/complete';
    const send = async (otp: string, status: number, code = 'x') => {
      const done = api.complete('w1', otp, '');
      const req = h.expectOne(url);
      const key = req.request.headers.get('Idempotency-Key');
      req.flush({ error: { code } }, { status, statusText: 'x' });
      await done.catch(() => undefined);
      return key;
    };
    // The lock answers 429, which by itself drops nothing.
    for (const [status, code] of [[409, 'not_open'], [429, 'otp_locked']] as const) {
      const lost = await send('111111', 500);
      await send('222222', status, code);
      expect(await send('111111', 500), code).not.toBe(lost);
    }
  });

  it('keeps the key while the same write has not succeeded, and only then', async () => {
    const { api, http: h } = http();
    const send = async (amount: number, ok: boolean) => {
      const done = api.createCredit({ customer_uuid: 'u', metal: 'gold', amount_paise: amount, discount_paise: 0 });
      const req = h.expectOne('/v1/counter/credits');
      const key = req.request.headers.get('Idempotency-Key');
      if (ok) req.flush({});
      else req.error(new ProgressEvent('error'));
      await done.catch(() => undefined);
      return key;
    };
    const lost = await send(100, false);
    const other = await send(200, false);
    const retried = await send(100, true);
    const next = await send(100, true);
    expect(other).not.toBe(lost);
    expect(retried).toBe(lost);
    expect(next).not.toBe(lost);
  });
});

describe('CounterCreditComponent', () => {
  it('sends paise, shows the server figures and confirms with the code', async () => {
    const api = {
      searchCustomer: vi.fn().mockResolvedValue(match()),
      createCredit: vi.fn().mockResolvedValue(credit()),
      confirmCredit: vi.fn().mockResolvedValue(credit({ status: 'confirmed', balance_mg: 812 })),
    };
    const { f, el, seen } = setup(CounterCreditComponent, api);
    await settle(f);
    translated(el, seen);
    await find(f, el, ' 9876543210 ');
    expect(api.searchCustomer).toHaveBeenCalledWith('9876543210');
    expect(q(el, '.match').textContent).toContain('******3210');
    translated(el, seen);
    type(el, '#cc-amount', '6000');
    type(el, '#cc-discount', '100');
    submit(q(el, 'form.create'));
    await settle(f);
    expect(api.createCredit).toHaveBeenCalledWith({ customer_uuid: 'u1', metal: 'gold', amount_paise: 600000, discount_paise: 10000 });
    expect(q(el, '.payable').textContent).toBe('₹5,900.00');
    expect(el.textContent).toContain('0.812 g');
    translated(el, seen);
    type(el, '#cc-code', '123456');
    submit(q(el, 'form.confirm'));
    await settle(f);
    expect(api.confirmCredit).toHaveBeenCalledWith('c1', '123456');
    expect(q(el, '.status').textContent).toContain('counter.status.confirmed');
    expect(el.querySelector('form.confirm')).toBeNull();
  });

  it('refuses bad input without a request', async () => {
    const api = { createCredit: vi.fn(), searchCustomer: vi.fn().mockResolvedValue(match()) };
    const { f, el } = setup(CounterCreditComponent, api);
    await settle(f);
    for (const [found, amount, discount, key] of [
      [false, '10', '', 'counter.error.customer'],
      [true, '10.001', '', 'counter.error.amount'],
      [true, '10', '10', 'counter.error.discount'],
    ] as const) {
      if (found) await find(f, el);
      type(el, '#cc-amount', amount);
      type(el, '#cc-discount', discount);
      submit(q(el, 'form.create'));
      await settle(f);
      expect(q(el, '.cs-error').textContent).toContain(key);
    }
    expect(api.createCredit).not.toHaveBeenCalled();
  });

  it('reads the credit again when the server says it is closed', async () => {
    const api = {
      credit: vi.fn().mockResolvedValueOnce(credit()).mockResolvedValueOnce(credit({ status: 'cancelled' })),
      cancelCredit: vi.fn().mockRejectedValue(new ApiError(409, 'not_pending')),
    };
    const { f, el } = setup(CounterCreditComponent, api);
    await settle(f);
    type(el, '#cc-find', 'c1');
    submit(q(el, 'form.lookup'));
    await settle(f);
    q(el, 'button.cancel').click();
    await settle(f);
    expect(q(el, '.status').textContent).toContain('counter.status.cancelled');
    expect(q(el, '.cs-error').textContent).toContain('counter.error.notPending');
  });
});

describe('CounterCreditComponent customer search', () => {
  async function screen(api: object) {
    const s = setup(CounterCreditComponent, { createCredit: vi.fn().mockResolvedValue(credit()), ...api });
    await settle(s.f);
    type(s.el, '#cc-amount', '10');
    return s;
  }
  const create = async (s: Awaited<ReturnType<typeof screen>>) => {
    submit(q(s.el, 'form.create'));
    await settle(s.f);
  };

  it('forgets the customer once the number is changed', async () => {
    const api = { createCredit: vi.fn(), searchCustomer: vi.fn().mockResolvedValue(match()) };
    const s = await screen(api);
    await find(s.f, s.el);
    type(s.el, '#cc-phone', '987654321');
    await create(s);
    expect(s.el.querySelector('.match')).toBeNull();
    expect(q(s.el, '.cs-error').textContent).toContain('counter.error.customer');
    expect(api.createCredit).not.toHaveBeenCalled();
  });

  it('drops an answer for a number that was changed while it was on its way', async () => {
    let finish!: (v: unknown) => void;
    const api = { createCredit: vi.fn(), searchCustomer: vi.fn().mockReturnValue(new Promise((r) => (finish = r))) };
    const s = await screen(api);
    type(s.el, '#cc-phone', '9876543210');
    submit(q(s.el, 'form.search'));
    submit(q(s.el, 'form.search'));
    type(s.el, '#cc-phone', '9876500000');
    finish(match());
    await settle(s.f);
    await create(s);
    expect(api.searchCustomer).toHaveBeenCalledTimes(1);
    expect(s.el.querySelector('.match')).toBeNull();
    expect(api.createCredit).not.toHaveBeenCalled();
  });

  it('says what is wrong with a search, and keeps no earlier customer', async () => {
    const api = { createCredit: vi.fn(), searchCustomer: vi.fn() };
    const s = await screen(api);
    for (const [status, code, key] of [
      [404, 'customer_not_found', 'counter.error.phoneNotFound'],
      [400, 'invalid_phone', 'counter.error.phone'],
      [429, 'rate_limited', 'counter.error.searchLimit'],
    ] as const) {
      api.searchCustomer.mockResolvedValueOnce(match()).mockRejectedValueOnce(new ApiError(status, code));
      await find(s.f, s.el);
      // Searched again without touching the number: the earlier answer must not stay.
      submit(q(s.el, 'form.search'));
      await settle(s.f);
      expect(q(s.el, 'app-customer-search .cs-error').textContent, code).toContain(key);
      expect(s.el.querySelector('.match'), code).toBeNull();
      await create(s);
      expect(api.createCredit).not.toHaveBeenCalled();
      translated(s.el, s.seen);
    }
  });

  it('drops a refusal for a number that was changed while it was on its way', async () => {
    let fail!: (e: unknown) => void;
    const api = { searchCustomer: vi.fn().mockReturnValue(new Promise((_, r) => (fail = r))) };
    const s = await screen(api);
    type(s.el, '#cc-phone', '9876543210');
    submit(q(s.el, 'form.search'));
    type(s.el, '#cc-phone', '9876500000');
    fail(new ApiError(404, 'customer_not_found'));
    await settle(s.f);
    expect(s.el.textContent).not.toContain('counter.error.phoneNotFound');
  });

  it('takes the reminder away once found, shows who the credit is for and searches no one while creating', async () => {
    let finish!: (v: unknown) => void;
    const api = {
      createCredit: vi.fn().mockReturnValue(new Promise((r) => (finish = r))),
      searchCustomer: vi.fn().mockResolvedValue(match()),
    };
    const s = await screen(api);
    await create(s);
    expect(q(s.el, '.cs-error').textContent).toContain('counter.error.customer');
    await find(s.f, s.el);
    expect(s.el.textContent).not.toContain('counter.error.customer');
    submit(q(s.el, 'form.create'));
    s.f.detectChanges();
    expect(q<HTMLInputElement>(s.el, '#cc-phone').readOnly).toBe(true);
    submit(q(s.el, 'form.search'));
    await settle(s.f);
    expect(api.searchCustomer).toHaveBeenCalledTimes(1);
    finish(credit());
    await settle(s.f);
    expect(q(s.el, '.searched').textContent).toContain('A*** ******3210');
  });

  it('takes the reminder away when a search is refused, so only one message shows', async () => {
    const api = { searchCustomer: vi.fn().mockRejectedValue(new ApiError(404, 'customer_not_found')) };
    const s = await screen(api);
    await create(s);
    await find(s.f, s.el);
    expect(s.el.querySelectorAll('.cs-error')).toHaveLength(1);
    expect(q(s.el, 'app-customer-search .cs-error').textContent).toContain('counter.error.phoneNotFound');
  });

  it('asks for nothing without a number, and for a new one after a new credit', async () => {
    const api = { searchCustomer: vi.fn().mockResolvedValue(match({ name_masked: '', kyc_tier: 'full' })) };
    const s = await screen(api);
    await find(s.f, s.el, '  ');
    expect(api.searchCustomer).not.toHaveBeenCalled();
    await find(s.f, s.el);
    expect(q(s.el, '.match').textContent).toContain('counter.noName');
    expect(q(s.el, '.match').textContent).toContain('counter.kyc.full');
    translated(s.el, s.seen);
    await create(s);
    q(s.el, 'button.new').click();
    await settle(s.f);
    expect(q<HTMLInputElement>(s.el, '#cc-phone').value).toBe('');
    type(s.el, '#cc-amount', '10');
    await create(s);
    expect(q(s.el, '.cs-error').textContent).toContain('counter.error.customer');
  });
});

describe('CounterCreditComponent while a write is on its way', () => {
  async function pending(api: object) {
    const s = setup(CounterCreditComponent, { credit: vi.fn().mockResolvedValue(credit()), ...api });
    await settle(s.f);
    type(s.el, '#cc-find', 'c1');
    submit(q(s.el, 'form.lookup'));
    await settle(s.f);
    type(s.el, '#cc-code', '123456');
    return s;
  }

  it('confirms once, and does not start a new credit until the answer is here', async () => {
    let finish!: (v: unknown) => void;
    const api = { confirmCredit: vi.fn().mockReturnValue(new Promise((r) => (finish = r))) };
    const { f, el } = await pending(api);
    submit(q(el, 'form.confirm'));
    submit(q(el, 'form.confirm'));
    f.detectChanges();
    expect(q<HTMLButtonElement>(el, 'button.new').disabled).toBe(true);
    f.componentInstance.clear();
    expect(f.componentInstance.credit()).not.toBeNull();
    finish(credit({ status: 'confirmed' }));
    await settle(f);
    expect(api.confirmCredit).toHaveBeenCalledTimes(1);
    q(el, 'button.new').click();
    await settle(f);
    expect(el.querySelector('form.create')).not.toBeNull();
  });

  it('drops the code when locked, even if reading the credit again fails', async () => {
    const api = {
      credit: vi.fn().mockResolvedValueOnce(credit()).mockRejectedValue(new ApiError(0, 'network')),
      confirmCredit: vi.fn().mockRejectedValue(new ApiError(429, 'otp_locked')),
    };
    const { f, el } = await pending(api);
    submit(q(el, 'form.confirm'));
    await settle(f);
    expect(f.componentInstance.code()).toBe('');
    expect(q(el, '.cs-error').textContent).toContain('counter.error.locked');
  });
});

describe('CounterQueueComponent', () => {
  async function typed(api: object) {
    const s = setup(CounterQueueComponent, api);
    await settle(s.f);
    type(s.el, 'input.code', '123456');
    type(s.el, 'input.note', 'coin');
    q(s.el, 'button.reject').click();
    await settle(s.f);
    type(s.el, 'input.reason', 'left');
    return s;
  }
  const kept = (c: CounterQueueComponent) => [c.codes(), c.notes(), c.reasons()];
  /** The first read answers, every later one fails: only the write itself can have dropped what was typed. */
  const once = () =>
    vi.fn().mockResolvedValueOnce({ items: [item()], more: false }).mockRejectedValue(new ApiError(0, 'network'));

  it('keeps nothing typed after completing or rejecting', async () => {
    for (const [button, form] of [['form.complete', true], ['button.reject-yes', false]] as const) {
      TestBed.resetTestingModule();
      const api = {
        queue: once(),
        complete: vi.fn().mockResolvedValue({ uuid: 'w1', status: 'completed', quantity_mg: 1, payout_type: 'coin' }),
        reject: vi.fn().mockResolvedValue({}),
      };
      const { f, el } = await typed(api);
      if (form) submit(q(el, button));
      else q(el, button).click();
      await settle(f);
      expect(kept(f.componentInstance)).toEqual([{}, {}, {}]);
    }
  });

  it('drops the code when the request turns out to be closed', async () => {
    const api = { queue: once(), complete: vi.fn().mockRejectedValue(new ApiError(409, 'not_open')) };
    const { f, el } = await typed(api);
    submit(q(el, 'form.complete'));
    await settle(f);
    expect(f.componentInstance.codes()).toEqual({});
  });

  it('keeps no code for a request that is on hold or gone at the next read', async () => {
    for (const items of [[item({ on_hold: true })], []]) {
      TestBed.resetTestingModule();
      const api = { queue: vi.fn().mockResolvedValueOnce({ items: [item()], more: false }).mockResolvedValue({ items, more: false }) };
      const { f, el } = await typed(api);
      q(el, 'button.refresh').click();
      await settle(f);
      expect(f.componentInstance.codes()).toEqual({});
    }
  });

  it('shows the latest read when an older one answers after it', async () => {
    let first!: (v: unknown) => void;
    const api = {
      queue: vi.fn()
        .mockReturnValueOnce(new Promise((r) => (first = r)))
        .mockResolvedValue({ items: [item({ uuid: 'new' })], more: false }),
    };
    const { f, el } = setup(CounterQueueComponent, api);
    f.detectChanges();
    q(el, 'button.refresh').click();
    for (let i = 0; i < 20; i++) await Promise.resolve();
    first({ items: [item({ uuid: 'old' })], more: false });
    await settle(f);
    expect(el.querySelector('[data-withdrawal]')!.getAttribute('data-withdrawal')).toBe('new');
  });

  it('accepts a requested withdrawal and reads the queue again', async () => {
    const api = {
      queue: vi.fn()
        .mockResolvedValueOnce({ items: [item({ status: 'requested' })], more: false })
        .mockResolvedValue({ items: [item()], more: false }),
      accept: vi.fn().mockResolvedValue({}),
    };
    const { f, el, seen } = setup(CounterQueueComponent, api);
    await settle(f);
    expect(el.querySelector('form.complete')).toBeNull();
    translated(el, seen);
    q(el, 'button.accept').click();
    await settle(f);
    expect(api.accept).toHaveBeenCalledWith('w1');
    expect(el.querySelector('form.complete')).not.toBeNull();
    translated(el, seen);
  });

  it('completes with the code once, and shows the weight and no price', async () => {
    let finish!: (v: unknown) => void;
    const api = {
      queue: vi.fn().mockResolvedValueOnce({ items: [item()], more: false }).mockResolvedValue({ items: [], more: false }),
      complete: vi.fn().mockReturnValue(new Promise((r) => (finish = r))),
    };
    const { f, el, seen } = setup(CounterQueueComponent, api);
    await settle(f);
    type(el, 'input.code', '123456');
    type(el, 'input.note', ' coin ');
    submit(q(el, 'form.complete'));
    submit(q(el, 'form.complete'));
    finish({ uuid: 'w1', status: 'completed', quantity_mg: 4000, payout_type: 'coin', balance_mg: 0 });
    await settle(f);
    expect(api.complete).toHaveBeenCalledTimes(1);
    expect(api.complete).toHaveBeenCalledWith('w1', '123456', 'coin');
    expect(q(el, '.receipt').textContent).toContain('4.000');
    expect(q(el, '.receipt').textContent).not.toContain('₹');
    expect(el.querySelector('[data-withdrawal]')).toBeNull();
    translated(el, seen);
  });

  it('rejects only after a second click, with the reason', async () => {
    const api = {
      queue: vi.fn().mockResolvedValue({ items: [item()], more: false }),
      reject: vi.fn().mockResolvedValue({}),
    };
    const { f, el } = setup(CounterQueueComponent, api);
    await settle(f);
    q(el, 'button.reject').click();
    await settle(f);
    expect(api.reject).not.toHaveBeenCalled();
    type(el, 'input.reason', 'left');
    q(el, 'button.reject-yes').click();
    await settle(f);
    expect(api.reject).toHaveBeenCalledWith('w1', 'left');
  });

  it('offers no completion for a held request, and says why a refused one failed', async () => {
    const api = {
      queue: vi.fn()
        .mockResolvedValueOnce({ items: [item()], more: false })
        .mockResolvedValue({ items: [item({ on_hold: true })], more: false }),
      complete: vi.fn().mockRejectedValue(new ApiError(409, 'on_hold')),
    };
    const { f, el } = setup(CounterQueueComponent, api);
    await settle(f);
    type(el, 'input.code', '123456');
    submit(q(el, 'form.complete'));
    await settle(f);
    expect(q(el, '.cs-error').textContent).toContain('counter.error.onHold');
    expect(el.querySelector('form.complete')).toBeNull();
    expect(el.querySelector('.hold')).not.toBeNull();
  });
});

describe('CounterCreditComponent adding a walk-in customer', () => {
  const notFound = () => new ApiError(404, 'customer_not_found');

  async function unknown(api: object) {
    const s = setup(CounterCreditComponent, { searchCustomer: vi.fn().mockRejectedValue(notFound()), ...api });
    await settle(s.f);
    await find(s.f, s.el);
    return s;
  }

  async function fill(s: Awaited<ReturnType<typeof unknown>>, first = 'Asha') {
    q(s.el, 'button.add').click();
    await settle(s.f);
    type(s.el, '#cc-first', first);
    submit(q(s.el, 'form.add-details'));
    await settle(s.f);
  }

  async function enter(s: Awaited<ReturnType<typeof unknown>>, code: string) {
    type(s.el, '#cc-add-code', code);
    submit(q(s.el, 'form.add-confirm'));
    await settle(s.f);
  }

  const sent = { status: 'code_sent', request_uuid: 'r1', expires_at: '2026-12-25T10:00:00Z' };

  it('offers to add only a number that was not found', async () => {
    const s = await unknown({});
    expect(s.el.querySelector('button.add')).not.toBeNull();
    translated(s.el, s.seen);
    type(s.el, '#cc-phone', '9876500000');
    s.f.detectChanges();
    expect(s.el.querySelector('app-add-customer')).toBeNull();
  });

  it('offers nothing after another refusal', async () => {
    const s = await unknown({ searchCustomer: vi.fn().mockRejectedValue(new ApiError(429, 'rate_limited')) });
    expect(s.el.querySelector('app-add-customer')).toBeNull();
  });

  it('sends the name, takes the code and goes on with the credit for that customer', async () => {
    const api = {
      addCustomer: vi.fn().mockResolvedValue(sent),
      confirmCustomer: vi.fn().mockResolvedValue({ status: 'added', customer: match({ uuid: 'new' }) }),
      createCredit: vi.fn().mockResolvedValue(credit({ customer_uuid: 'new' })),
    };
    const s = await unknown(api);
    await fill(s, '  ');
    expect(api.addCustomer).not.toHaveBeenCalled();
    expect(q(s.el, 'app-add-customer .cs-error').textContent).toContain('counter.error.firstName');
    type(s.el, '#cc-first', ' Asha ');
    submit(q(s.el, 'form.add-details'));
    await settle(s.f);
    expect(api.addCustomer).toHaveBeenCalledWith({ phone: '9876543210', first_name: 'Asha', last_name: '' });
    // One message at a time: what the search said is gone once the add has started.
    expect(s.el.querySelectorAll('.cs-error')).toHaveLength(0);
    translated(s.el, s.seen);
    await enter(s, '12');
    expect(api.confirmCustomer).not.toHaveBeenCalled();
    await enter(s, '123456');
    expect(api.confirmCustomer).toHaveBeenCalledWith('r1', '123456');
    expect(s.el.querySelector('app-add-customer')).toBeNull();
    expect(s.el.querySelectorAll('.cs-error')).toHaveLength(0);
    expect(q(s.el, '.match').textContent).toContain('A***');
    type(s.el, '#cc-amount', '10');
    submit(q(s.el, 'form.create'));
    await settle(s.f);
    expect(api.createCredit).toHaveBeenCalledWith({ customer_uuid: 'new', metal: 'gold', amount_paise: 1000, discount_paise: 0 });
  });

  it('shows the customer when the number has an account by now', async () => {
    const s = await unknown({ addCustomer: vi.fn().mockResolvedValue({ status: 'existing', customer: match() }) });
    await fill(s);
    expect(s.el.querySelector('app-add-customer')).toBeNull();
    expect(q(s.el, '.match').textContent).toContain('******3210');
  });

  it('keeps the code entry after a wrong code and drops it once the code is finished', async () => {
    const api = { addCustomer: vi.fn().mockResolvedValue(sent), confirmCustomer: vi.fn() };
    const s = await unknown(api);
    await fill(s);
    for (const [error, key, open] of [
      [new ApiError(422, 'invalid_otp'), 'error.invalidOtp', true],
      [new ApiError(429, 'otp_locked'), 'counter.error.codeLocked', false],
      [new ApiError(410, 'quote_expired'), 'counter.error.codeExpired', false],
    ] as const) {
      if (!s.el.querySelector('form.add-confirm')) {
        submit(q(s.el, 'form.add-details'));
        await settle(s.f);
      }
      api.confirmCustomer.mockRejectedValueOnce(error);
      await enter(s, '000000');
      expect(q(s.el, 'app-add-customer .cs-error').textContent, key).toContain(key);
      expect(s.el.querySelector('form.add-confirm') !== null, key).toBe(open);
    }
    expect(s.el.querySelector('.match')).toBeNull();
  });

  it('gives no one the answer for a number that was changed meanwhile', async () => {
    let finish!: (v: unknown) => void;
    const api = { addCustomer: vi.fn().mockReturnValue(new Promise((r) => (finish = r))) };
    const s = await unknown(api);
    await fill(s);
    type(s.el, '#cc-phone', '9876500000');
    finish({ status: 'existing', customer: match() });
    await settle(s.f);
    expect(s.el.querySelector('.match')).toBeNull();
  });
});
