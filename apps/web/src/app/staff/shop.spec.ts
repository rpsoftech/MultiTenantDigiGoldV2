import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Type } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiError } from '../api/api-error';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { DashboardComponent } from './dashboard.component';
import { DataExportsComponent } from './data-exports.component';
import { ShopApi } from './shop-api';
import { ShopSipsComponent } from './shop-sips.component';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';
import { StaffNavComponent } from './staff-nav.component';
import { TeamComponent } from './team.component';
import { TransactionsComponent } from './transactions.component';

const at = '2026-12-01T10:00:00Z';
const session = () =>
  TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });

function setup<T>(component: Type<T>, api: object, signedIn = true) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: ShopApi, useValue: api }, { provide: StaffApi, useValue: {} }, markedTranslation(seen)],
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
const submit = (el: Element, sel: string) => q(el, sel).dispatchEvent(new Event('submit'));
/** The shop's own data is marked, and left out of the translation check. */
const translated = (el: HTMLElement, seen: Set<string>) => {
  const copy = el.cloneNode(true) as HTMLElement;
  copy.querySelectorAll('[data-value]').forEach((n) => n.remove());
  expectAllTranslated(copy, seen);
};

describe('shop screens routing and menu', () => {
  it('has a browser rendered route for each screen', () => {
    for (const path of ['admin/dashboard', 'admin/sips', 'admin/transactions', 'admin/staff', 'admin/exports']) {
      expect(routes.some((r) => r.path === path), path).toBe(true);
      expect(serverRoutes.find((r) => r.path === path)?.renderMode, path).toBeDefined();
      expect(serverRoutes.findIndex((r) => r.path === path)).toBeLessThan(serverRoutes.findIndex((r) => r.path === '**'));
    }
  });

  it('links every owner screen once', async () => {
    const { f, el, seen } = setup(StaffNavComponent, {});
    await settle(f);
    expect(Array.from(el.querySelectorAll('a'), (a) => a.getAttribute('href'))).toEqual([
      'dashboard', 'counter', 'withdrawals', 'customers', 'sips', 'transactions', 'refunds', 'vendor-orders', 'invoices', 'reconciliation', 'invoice-settings', 'fraud', 'support',
      'pricing', 'page-config', 'provider-configs', 'webhooks', 'api-keys', 'staff', 'exports', 'password',
    ].map((p) => `/admin/${p}`));
    translated(el, seen);
  });

  it('sends a signed out visitor to the staff sign in, and asks for nothing', async () => {
    const api = { metrics: vi.fn(), sips: vi.fn(), sipSummary: vi.fn(), staff: vi.fn(), exports: vi.fn() };
    const screens: [Type<unknown>, string][] = [
      [DashboardComponent, '/admin/dashboard'], [ShopSipsComponent, '/admin/sips'], [TeamComponent, '/admin/staff'],
      [TransactionsComponent, '/admin/transactions'], [DataExportsComponent, '/admin/exports'],
    ];
    for (const [component, path] of screens) {
      TestBed.resetTestingModule();
      const { f, nav } = setup(component, api, false);
      await settle(f);
      expect(nav).toHaveBeenCalledWith(['/admin/login'], { queryParams: { return: path } });
    }
    for (const call of Object.values(api)) expect(call).not.toHaveBeenCalled();
  });
});

describe('the dashboard and vendor orders', () => {
  const period = { purchases: { count: 0, amount_paise: 0, gold_mg: 0, silver_mg: 0 }, by_type: [] };
  const metrics = () => vi.fn().mockResolvedValue({ today: period, week: period, month: period, year: period });
  const show = async (vendorOrders: unknown) => {
    const api = { metrics: metrics(), vendorOrders };
    const s = setup(DashboardComponent, api);
    await settle(s.f);
    return s;
  };

  it('counts what waits and failed, with a link to it', async () => {
    const { el, seen } = await show(vi.fn().mockResolvedValue({ items: [], counts: { waiting: 2, failed: 1 } }));
    expect(q(el, '.vendor .waiting').textContent).toBe('2');
    expect(q(el, '.vendor .failed').textContent).toBe('1');
    expect(q(el, '.vendor a').getAttribute('href')).toBe('/admin/vendor-orders');
    translated(el, seen);
  });

  it.each([
    ['nothing waits', vi.fn().mockResolvedValue({ items: [], counts: { waiting: 0, failed: 0 } })],
    ['the role may not read them', vi.fn().mockRejectedValue(new ApiError(403, 'forbidden'))],
  ])('shows no count and no error when %s', async (_, vendorOrders) => {
    const { el } = await show(vendorOrders);
    expect(el.querySelector('.vendor')).toBeNull();
    expect(el.textContent).not.toContain('error.');
  });
});

describe('DataExportsComponent with a bare error answer', () => {
  it.each([
    [404, '⟦shop.error.exportsOff⟧'],
    [502, '⟦error.generic⟧'],
  ])('reads a bare %i answer as %s', async (status, message) => {
    const { f, el } = setup(DataExportsComponent, { exports: vi.fn().mockRejectedValue(new ApiError(status, 'http_error')) });
    await settle(f);
    expect(el.textContent).toContain(message);
  });
});

describe('ShopApi', () => {
  function http() {
    sessionStorage.clear();
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    session();
    return { api: TestBed.inject(ShopApi), http: TestBed.inject(HttpTestingController) };
  }

  it('calls the routes of the contract with the staff token', async () => {
    const { api, http: h } = http();
    const staff = { email: 'e@x.in', role: 'accountant' as const, password: 'p' };
    const calls: [() => Promise<unknown>, string, string, unknown][] = [
      [() => api.metrics(), 'GET', '/v1/admin/metrics', null],
      [() => api.sips({ status: '', failing: false }), 'GET', '/v1/admin/sips', null],
      [() => api.sips({ status: 'paused', failing: true }, 'u1'), 'GET',
        '/v1/admin/sips?status=paused&failing=true&before=u1', null],
      [() => api.sipSummary(), 'GET', '/v1/admin/sips/summary', null],
      [() => api.staff(), 'GET', '/v1/admin/staff', null],
      [() => api.addStaff(staff), 'POST', '/v1/admin/staff', staff],
      [() => api.changeStaff('u1', { active: false }), 'PATCH', '/v1/admin/staff/u1', { active: false }],
      [() => api.resetTwoFactor('u1'), 'POST', '/v1/admin/staff/u1/reset-totp', null],
      [() => api.exports(), 'GET', '/v1/admin/exports', null],
      [() => api.export('x1'), 'GET', '/v1/admin/exports/x1', null],
    ];
    for (const [call, method, url, body] of calls) {
      const done = call();
      const req = h.expectOne(url);
      expect(req.request.method, url).toBe(method);
      expect(req.request.body ?? null, url).toEqual(body);
      expect(req.request.headers.get('Authorization')).toBe('Bearer a');
      req.flush({ items: [] });
      await done;
    }
  });

  it('sends the idempotency key with an export request and builds the download link', async () => {
    const { api, http: h } = http();
    const asked = api.requestExport('key-12345678');
    const req = h.expectOne('/v1/admin/exports');
    expect(req.request.headers.get('Idempotency-Key')).toBe('key-12345678');
    req.flush({});
    await asked;
    const link = api.exportLink('x1');
    h.expectOne('/v1/admin/exports/x1/link').flush({ url: '/v1/exports/download?token=t' });
    expect(await link).toBe('/v1/exports/download?token=t');
  });

  it('reads the CSV as text, and the code of a refused one', async () => {
    const { api, http: h } = http();
    const ok = api.transactionsCsv('2026-04-01', '2026-04-30');
    const req = h.expectOne('/v1/admin/transactions/export?from=2026-04-01&to=2026-04-30');
    expect(req.request.responseType).toBe('text');
    req.flush('a,b\n1,2\n');
    expect(await ok).toBe('a,b\n1,2\n');

    const bad = api.transactionsCsv('2026-04-01', '2026-04-30').catch((e: unknown) => e);
    h.expectOne(() => true).flush('{"error":{"code":"too_many_rows","message":"m"}}', { status: 400, statusText: 'x' });
    expect(((await bad) as ApiError).code).toBe('too_many_rows');
  });
});

describe('shop screens', () => {
  it('shows the four periods with server numbers', async () => {
    const period = {
      from: at, to: at, purchases: { count: 2, amount_paise: 150000, gold_mg: 1500, silver_mg: 0 },
      by_type: [{ type: 'buy_online', metal: 'gold', count: 2, amount_paise: 150000, quantity_mg: 1500, reversed_count: 1 }],
    };
    const api = {
      metrics: vi.fn().mockResolvedValue({ today: period, week: period, month: period, year: period }),
      vendorOrders: vi.fn().mockResolvedValue({ items: [], counts: { waiting: 0, failed: 0 } }),
    };
    const { f, el, seen } = setup(DashboardComponent, api);
    await settle(f);
    expect(el.querySelectorAll('section[data-period]')).toHaveLength(4);
    expect(q(el, '[data-period=today] .amount').textContent).toBe('₹1,500.00');
    expect(q(el, '[data-period=today] .gold').textContent).toBe('1.500 g');
    translated(el, seen);
  });

  it('pages SIPs with the filter the list was made with', async () => {
    const day = { date: '2026-12-01', count: 1, amount_paise: 100, by_outcome: [{ outcome: 'scheduled', count: 1, amount_paise: 100 }] };
    const plan = (uuid: string) => ({
      uuid, customer_name: 'Asha', customer_phone: '98', metal: 'gold', amount_paise: 100, frequency: 'daily',
      run_time: '10:00', status: 'active', failure_count: 0, next_run_at: at, last_outcome: 'skipped_late',
    });
    const api = {
      sipSummary: vi.fn().mockResolvedValue({ today: day, tomorrow: day }),
      sips: vi.fn().mockResolvedValueOnce({ items: [plan('p1')], next_before: 'p1' })
        .mockResolvedValueOnce({ items: [plan('p2')], next_before: '' }),
    };
    const { f, el, seen } = setup(ShopSipsComponent, api);
    await settle(f);
    translated(el, seen);
    const box = q<HTMLInputElement>(el, '#sip-failing');
    box.checked = true;
    box.dispatchEvent(new Event('change'));
    q(el, 'button.more').click();
    await settle(f);
    expect(api.sips).toHaveBeenLastCalledWith({ status: '', failing: false }, 'p1');
    expect(el.querySelectorAll('tr[data-sip]')).toHaveLength(2);
    expect(el.querySelector('button.more')).toBeNull();
  });

  it('hands the CSV to the browser under the range as its name', async () => {
    const api = { transactionsCsv: vi.fn().mockResolvedValue('a\n') };
    const { f, el, seen } = setup(TransactionsComponent, api);
    await settle(f);
    submit(el, 'form');
    await settle(f);
    expect(api.transactionsCsv).not.toHaveBeenCalled();
    expect(el.textContent).toContain('⟦shop.error.badRange⟧');

    URL.createObjectURL = vi.fn(() => 'blob:x');
    URL.revokeObjectURL = vi.fn();
    const names: string[] = [];
    const onPage: boolean[] = [];
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      names.push(this.download);
      onPage.push(this.isConnected);
    });
    vi.useFakeTimers({ toFake: ['setTimeout'] });
    type(el, '#txn-from', '2026-04-01');
    type(el, '#txn-to', '2026-04-30');
    submit(el, 'form');
    await settle(f);
    expect(api.transactionsCsv).toHaveBeenCalledWith('2026-04-01', '2026-04-30');
    expect(names).toEqual(['transactions-2026-04-01-to-2026-04-30.csv']);
    // The link was on the page for the click only, and the file is still there for the browser to read.
    expect(onPage).toEqual([true]);
    expect(document.querySelector('a[download]')).toBeNull();
    expect(URL.revokeObjectURL).not.toHaveBeenCalled();
    vi.runOnlyPendingTimers();
    expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:x');
    vi.useRealTimers();
    translated(el, seen);
    click.mockRestore();
  });

  const signInAs = (role: string) =>
    TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's', role } });

  function openAs(role: string, api: object) {
    sessionStorage.clear();
    const seen = new Set<string>();
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: ShopApi, useValue: api }, { provide: StaffApi, useValue: {} }, markedTranslation(seen)],
    });
    signInAs(role);
    const f = TestBed.createComponent(TransactionsComponent);
    return { f, el: f.nativeElement as HTMLElement, seen };
  }

  it('lets the owner reverse a credit after asking again, with one key per request', async () => {
    const done = { transaction_uuid: 't1', entry_uuid: 'e1', metal: 'gold', quantity_mg: -1000, balance_mg: 2500 };
    const reverseTransaction = vi.fn().mockRejectedValueOnce(new ApiError(0, 'network', 'm')).mockResolvedValue(done);
    const { f, el, seen } = openAs('owner', { reverseTransaction });
    await settle(f);

    submit(el, 'form.reverse');
    await settle(f);
    expect(el.textContent).toContain('⟦txn.reverse.error.missing⟧');

    type(el, '#rev-id', ' t1 ');
    type(el, '#rev-reason', 'typed wrong');
    submit(el, 'form.reverse');
    await settle(f);
    expect(reverseTransaction).not.toHaveBeenCalled();
    q(el, '.reverse-yes').click();
    await settle(f);
    q(el, '.reverse-yes').click();
    await settle(f);

    const [first, second] = reverseTransaction.mock.calls;
    expect(first.slice(0, 2)).toEqual(['t1', 'typed wrong']);
    expect(second[2]).toBe(first[2]);
    expect(q(el, '.done').textContent).toContain('2.500 g');
    expect(q<HTMLInputElement>(el, '#rev-id').value).toBe('');
    translated(el, seen);
  });

  it('shows no reversal to an accountant', async () => {
    const { f, el } = openAs('accountant', {});
    await settle(f);
    expect(el.querySelector('form.reverse')).toBeNull();
  });

  const member = { uuid: 'u1', email: 'c@x.in', role: 'counter_staff', active: true, two_factor: true, created_at: at };

  it('adds staff and keeps the form when the server refuses', async () => {
    const api = {
      staff: vi.fn().mockResolvedValue([member]),
      addStaff: vi.fn().mockRejectedValueOnce(new ApiError(409, 'email_taken'))
        .mockResolvedValue({ ...member, uuid: 'u2', email: 'n@x.in' }),
    };
    const { f, el, seen } = setup(TeamComponent, api);
    await settle(f);
    type(el, '#new-email', ' n@x.in ');
    type(el, '#new-password', 'long-enough-pw');
    submit(el, 'form.add');
    await settle(f);
    expect(el.textContent).toContain('⟦shop.error.emailTaken⟧');
    expect(q<HTMLInputElement>(el, '#new-password').value).toBe('long-enough-pw');
    submit(el, 'form.add');
    await settle(f);
    expect(api.addStaff).toHaveBeenLastCalledWith({ email: 'n@x.in', role: 'counter_staff', password: 'long-enough-pw' });
    expect(el.querySelectorAll('section[data-staff]')).toHaveLength(2);
    expect(q<HTMLInputElement>(el, '#new-password').value).toBe('');
    translated(el, seen);
  });

  it('sends only what changed, and resets two step sign in after a second click', async () => {
    const api = {
      staff: vi.fn().mockResolvedValue([member]),
      changeStaff: vi.fn().mockResolvedValue({ ...member, active: false }),
      resetTwoFactor: vi.fn().mockResolvedValue(undefined),
    };
    const { f, el, seen } = setup(TeamComponent, api);
    await settle(f);
    const save = async () => {
      submit(el, 'form.change');
      await settle(f);
    };
    await save();
    expect(api.changeStaff).not.toHaveBeenCalled();
    q<HTMLInputElement>(el, '#u1-active').checked = false;
    await save();
    expect(api.changeStaff).toHaveBeenCalledExactlyOnceWith('u1', { active: false });

    q(el, 'button.reset').click();
    await settle(f);
    expect(api.resetTwoFactor).not.toHaveBeenCalled();
    translated(el, seen);
    q(el, 'button.reset-yes').click();
    await settle(f);
    expect(api.resetTwoFactor).toHaveBeenCalledWith('u1');
    expect(el.querySelector('button.reset')).toBeNull();
  });

  it('asks again with the same key after a lost answer, then links a finished export', async () => {
    const made = { uuid: 'x1', kind: 'on_demand', date: '2026-12-01', status: 'pending', created_at: at, expires_at: at };
    const api = {
      exports: vi.fn().mockResolvedValue([]),
      requestExport: vi.fn().mockRejectedValueOnce(new ApiError(0, 'network')).mockResolvedValue(made),
      export: vi.fn().mockResolvedValue({ ...made, status: 'completed', size_bytes: 10 }),
      exportLink: vi.fn().mockResolvedValue('/v1/exports/download?token=t'),
    };
    const { f, el, seen } = setup(DataExportsComponent, api);
    await settle(f);
    for (let i = 0; i < 3; i++) {
      q(el, 'button.request').click();
      await settle(f);
    }
    const keys = api.requestExport.mock.calls.map((c) => c[0]);
    expect(keys[1]).toBe(keys[0]);
    expect(keys[2]).not.toBe(keys[1]);
    expect(el.querySelectorAll('section[data-export]')).toHaveLength(1);
    q(el, 'button.check-one').click();
    await settle(f);
    q(el, 'button.link').click();
    await settle(f);
    expect(q<HTMLAnchorElement>(el, 'a[download]').getAttribute('href')).toBe('/v1/exports/download?token=t');
    translated(el, seen);
  });

  it('saves the row whose password field was submitted with Enter, then empties it', async () => {
    const other = { ...member, uuid: 'u2', email: 'o@x.in', role: 'accountant' };
    const api = {
      staff: vi.fn().mockResolvedValue([member, other]),
      changeStaff: vi.fn().mockImplementation((uuid: string) => Promise.resolve(uuid === 'u1' ? member : other)),
    };
    const { f, el } = setup(TeamComponent, api);
    await settle(f);
    // Enter in a field submits its form without any click on the button.
    const enter = async (uuid: string, password: string) => {
      type(el, `#${uuid}-password`, password);
      submit(el, `section[data-staff=${uuid}] form.change`);
      await settle(f);
    };
    await enter('u1', 'first-password');
    expect(api.changeStaff).toHaveBeenLastCalledWith('u1', { password: 'first-password' });
    expect(q<HTMLInputElement>(el, '#u1-password').value).toBe('');
    await enter('u2', 'second-password');
    expect(api.changeStaff).toHaveBeenLastCalledWith('u2', { password: 'second-password' });
    expect(api.changeStaff).toHaveBeenCalledTimes(2);
  });

  it('keeps the two step reset open and says why when it is refused', async () => {
    const api = {
      staff: vi.fn().mockResolvedValue([member]),
      resetTwoFactor: vi.fn().mockRejectedValue(new ApiError(409, 'not_enrolled')),
    };
    const { f, el } = setup(TeamComponent, api);
    await settle(f);
    q(el, 'button.reset').click();
    await settle(f);
    q(el, 'button.reset-yes').click();
    await settle(f);
    expect(el.textContent).toContain('⟦shop.error.notEnrolled⟧');
    expect(el.querySelector('button.reset-yes')).not.toBeNull();
    expect(el.textContent).toContain('⟦team.twoFactorOn⟧');
  });

  it('says only the owner may when the server answers 403', async () => {
    const api = { staff: vi.fn().mockRejectedValue(new ApiError(403, 'forbidden')) };
    const { f, el, nav } = setup(TeamComponent, api);
    await settle(f);
    expect(el.textContent).toContain('⟦error.ownerOnly⟧');
    expect(nav).not.toHaveBeenCalled();
  });

  it('keeps the summary error when the list loads, and shows a refused filter', async () => {
    const api = {
      sipSummary: vi.fn().mockRejectedValue(new ApiError(403, 'forbidden')),
      sips: vi.fn().mockResolvedValueOnce({ items: [], next_before: '' }).mockRejectedValue(new ApiError(0, 'network')),
    };
    const { f, el } = setup(ShopSipsComponent, api);
    await settle(f);
    expect(el.textContent).toContain('⟦error.ownerOnly⟧');
    submit(el, 'form');
    await settle(f);
    expect(el.textContent).toContain('⟦error.ownerOnly⟧');
    expect(el.textContent).toContain('⟦error.network⟧');
  });

  it('names each refusal of an export, and shows a size of nothing', async () => {
    const done = { uuid: 'x1', kind: 'nightly', date: '2026-12-01', status: 'completed', size_bytes: 0, created_at: at, expires_at: at };
    const api = { exports: vi.fn().mockResolvedValue([done]), requestExport: vi.fn(), exportLink: vi.fn() };
    const { f, el } = setup(DataExportsComponent, api);
    await settle(f);
    expect(el.textContent).toContain('⟦shopexport.bytes⟧ 0');
    for (const [call, button, code, key] of [
      [api.requestExport, 'button.request', 'too_many_pending', 'shop.error.tooManyPending'],
      [api.exportLink, 'button.link', 'not_ready', 'shop.error.notReady'],
      [api.exportLink, 'button.link', 'links_off', 'shop.error.linksOff'],
    ] as const) {
      call.mockRejectedValueOnce(new ApiError(409, code));
      q(el, button).click();
      await settle(f);
      expect(el.textContent).toContain(`⟦${key}⟧`);
    }
  });
});
