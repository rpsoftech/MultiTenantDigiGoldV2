import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { RenderMode } from '@angular/ssr';
import { ApiError } from '../api/api-error';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { FraudApi } from './fraud-api';
import { limitsForm, limitsFrom, parseScaled } from './fraud-form';
import { FraudReviewComponent } from './fraud-review.component';
import { FraudFlag, FraudSettings, FraudSettingsVersion } from './fraud-types';
import { StaffAuthService } from './staff-auth.service';

// Digits only ids and notes: server data is shown as it is, and must not look like an untranslated word.
const flag: FraudFlag = {
  uuid: '11', rule: 'unusual_withdrawal', severity: 'high', reason_code: 'withdrawal_large', rule_version: 1,
  settings_version: 2, status: 'open', hold: 'held', customer_uuid: '22', withdrawal_uuid: '33',
  inputs: { metal: 'gold', quantity_mg: 150000, limit_mg: 100000 }, created_at: '2026-12-01T10:00:00Z',
  decisions: [{ uuid: 'd1', decision: 'raised', hold: 'held', actor_type: 'system', created_at: '2026-12-01T10:00:00Z' }],
};
const closed: FraudFlag = { ...flag, status: 'dismissed', hold: 'released', resolution_note: '555' };

const settings: FraudSettings = {
  velocity: { enabled: true, window_minutes: 60, max_transactions: 10, max_daily_buy_paise: 50_000_000, max_daily_withdrawal_requests: 3, hold_withdrawals: true },
  withdrawal: { enabled: true, gold_large_mg: 100_000, silver_large_mg: 5_000_000, recent_buy_hours: 24, recent_buy_percent: 80, hold: true },
  duplicates: { enabled: false, lookback_hours: 48 },
};
const version: FraudSettingsVersion = { version: 0, default: true, settings };

const fakeApi = () => ({
  flags: vi.fn().mockResolvedValue({ items: [flag] }),
  flag: vi.fn().mockResolvedValue(flag),
  resolve: vi.fn().mockResolvedValue(closed),
  settings: vi.fn().mockResolvedValue(version),
  saveSettings: vi.fn().mockImplementation(async (s: FraudSettings) => ({ version: 1, default: false, settings: s })),
  history: vi.fn().mockResolvedValue([{ version: 1, default: false, settings, note: '777', created_at: '2026-12-01T10:00:00Z' }]),
});

function setup(api: object, signedIn = true) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({ providers: [provideRouter([]), { provide: FraudApi, useValue: api }, markedTranslation(seen)] });
  if (signedIn) {
    TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
  }
  const nav = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const f = TestBed.createComponent(FraudReviewComponent);
  return { f, el: f.nativeElement as HTMLElement, seen, nav };
}
const click = (el: HTMLElement, sel: string) => el.querySelector<HTMLButtonElement>(sel)!.click();
const type = (el: HTMLElement, sel: string, v: string) => {
  const i = el.querySelector<HTMLInputElement>(sel)!;
  i.value = v;
  i.dispatchEvent(new Event('input'));
};
const choose = (el: HTMLElement, sel: string, v: string) => {
  const s = el.querySelector<HTMLSelectElement>(sel)!;
  s.value = v;
  s.dispatchEvent(new Event('change'));
};
const saveLimits = (el: HTMLElement) => el.querySelector('app-fraud-limits form')!.dispatchEvent(new Event('submit'));
const openFirst = async (f: Parameters<typeof settle>[0], el: HTMLElement) => {
  await settle(f);
  click(el, '[data-flag="11"] button');
  await settle(f);
};

describe('fraud limit values', () => {
  it('round trips the stored limits without floating point', () => {
    const form = limitsForm(settings);
    expect(form['velocity.max_daily_buy_paise']).toBe('500000');
    expect(form['withdrawal.gold_large_mg']).toBe('100');
    expect(limitsFrom(form)).toEqual({ settings });
    expect(parseScaled('0.29', 2)).toBe(29);
    expect(parseScaled('1.005', 3)).toBe(1005);
  });

  it('refuses what the server would refuse', () => {
    for (const [field, bad] of [
      ['velocity.window_minutes', '1441'], ['velocity.max_transactions', '0'], ['velocity.max_transactions', '1.5'],
      ['velocity.max_daily_buy_paise', '1.005'], ['withdrawal.gold_large_mg', ''], ['withdrawal.recent_buy_percent', '101'],
    ] as const) {
      const r = limitsFrom({ ...limitsForm(settings), [field]: bad });
      expect('invalid' in r && `${r.invalid.group}.${r.invalid.key}`, `${field}=${bad}`).toBe(field);
    }
  });
});

describe('FraudReviewComponent', () => {
  it('lists open flags, filters and pages', async () => {
    const api = fakeApi();
    api.flags.mockResolvedValueOnce({ items: [flag], next_cursor: 'c1' }).mockResolvedValueOnce({ items: [{ ...flag, uuid: '44' }] });
    const { f, el, seen } = setup(api);
    await settle(f);
    expect(api.flags).toHaveBeenLastCalledWith({ status: 'open', rule: '', cursor: undefined });
    click(el, '.more');
    await settle(f);
    expect(api.flags).toHaveBeenLastCalledWith({ status: 'open', rule: '', cursor: 'c1' });
    expect(el.querySelectorAll('[data-flag]').length).toBe(2);
    expect(el.querySelector('.more')).toBeNull();
    expectAllTranslated(el, seen);
    api.flags.mockResolvedValue({ items: [] });
    choose(el, '#fr-status', '');
    await settle(f);
    choose(el, '#fr-rule', 'velocity');
    await settle(f);
    expect(api.flags).toHaveBeenLastCalledWith({ status: '', rule: 'velocity', cursor: undefined });
    expect(el.querySelector('.empty')).not.toBeNull();
  });

  it('shows one flag with its amounts and decision record', async () => {
    const { f, el, seen } = setup(fakeApi());
    await openFirst(f, el);
    const detail = el.querySelector('.detail')!;
    expect(detail.textContent).toContain('150.000 g');
    expect(detail.textContent).toContain('100.000 g');
    expect(detail.textContent).toContain('⟦metal.gold⟧');
    expect(detail.textContent).toContain('⟦fraud.decision.raised⟧');
    expectAllTranslated(el, seen);
  });

  it('does not resolve without a note', async () => {
    const api = fakeApi();
    const { f, el } = setup(api);
    await openFirst(f, el);
    type(el, '#fr-note', '   ');
    click(el, '.dismiss');
    click(el, '.confirm');
    await settle(f);
    expect(api.resolve).not.toHaveBeenCalled();
    expect(el.querySelector('.detail')!.textContent).toContain('⟦fraud.error.noteRequired⟧');
  });

  it.each([['.dismiss', 'dismissed'], ['.confirm', 'confirmed']])('resolves with %s and the note, then shows the result', async (button, resolution) => {
    const api = fakeApi();
    api.flag.mockResolvedValueOnce(flag).mockResolvedValue(closed);
    const { f, el, seen } = setup(api);
    await openFirst(f, el);
    type(el, '#fr-note', ' 555 ');
    click(el, button);
    await settle(f);
    expect(api.resolve).toHaveBeenCalledWith('11', resolution, '555');
    expect(el.querySelector('#fr-note')).toBeNull();
    expect(el.querySelector('.resolution')!.textContent).toContain('555');
    expect(api.flags).toHaveBeenCalledTimes(2);
    expectAllTranslated(el, seen);
  });

  it('shows the other decision when someone resolved it first', async () => {
    const api = fakeApi();
    api.flag.mockResolvedValueOnce(flag).mockResolvedValue(closed);
    api.resolve.mockRejectedValue(new ApiError(409, 'already_resolved'));
    const { f, el } = setup(api);
    await openFirst(f, el);
    type(el, '#fr-note', '555');
    click(el, '.confirm');
    await settle(f);
    expect(el.querySelector('#fr-note')).toBeNull();
    expect(el.querySelector('.detail')!.textContent).toContain('⟦fraud.error.alreadyResolved⟧');
  });

  it('reads the limits and saves the changed ones with the note', async () => {
    const api = fakeApi();
    const { f, el, seen } = setup(api);
    await settle(f);
    expect(el.querySelector('.limits .unset')).not.toBeNull();
    expect(el.querySelector('.history')!.textContent).toContain('777');
    type(el, '[id="fl-withdrawal.gold_large_mg"]', '12.5');
    type(el, '#fl-note', ' 888 ');
    saveLimits(el);
    await settle(f);
    expect(api.saveSettings).toHaveBeenCalledWith({ ...settings, withdrawal: { ...settings.withdrawal, gold_large_mg: 12500 } }, '888');
    expect(el.querySelector('.limits')!.textContent).toContain('⟦fraud.limits.saved⟧');
    expect(el.querySelector('.limits .unset')).toBeNull();
    expect(api.history).toHaveBeenCalledTimes(2);
    expectAllTranslated(el, seen);
  });

  it('names a limit it cannot save and sends nothing', async () => {
    const api = fakeApi();
    const { f, el, seen } = setup(api);
    await settle(f);
    type(el, '[id="fl-velocity.window_minutes"]', '0');
    saveLimits(el);
    await settle(f);
    expect(api.saveSettings).not.toHaveBeenCalled();
    expect(el.querySelector('.limits [role=alert]')!.textContent).toContain('⟦fraud.limit.velocity.window_minutes⟧');
    expectAllTranslated(el, seen);
  });

  it('tells a signed in non owner why nothing is shown', async () => {
    const api = fakeApi();
    for (const call of [api.flags, api.settings]) call.mockRejectedValue(new ApiError(403, 'forbidden'));
    const { f, el } = setup(api);
    await settle(f);
    expect(el.textContent).toContain('⟦error.ownerOnly⟧');
    expect(el.querySelector('form')).toBeNull();
  });

  /** A promise the test settles when it wants to. */
  const later = <T>() => {
    let resolve!: (v: T) => void;
    let reject!: (e: unknown) => void;
    const promise = new Promise<T>((ok, no) => ([resolve, reject] = [ok, no]));
    return { promise, resolve, reject };
  };

  it.each([
    ['succeeds', (d: ReturnType<typeof later<FraudFlag>>) => d.resolve(closed)],
    ['fails', (d: ReturnType<typeof later<FraudFlag>>) => d.reject(new ApiError(0, 'network'))],
    ['was already done', (d: ReturnType<typeof later<FraudFlag>>) => d.reject(new ApiError(409, 'already_resolved'))],
  ])('leaves a closed flag closed when a resolve %s afterwards', async (_, finish) => {
    const api = fakeApi();
    const answer = later<FraudFlag>();
    api.resolve.mockReturnValue(answer.promise);
    const { f, el } = setup(api);
    await openFirst(f, el);
    type(el, '#fr-note', '555');
    click(el, '.dismiss');
    click(el, '.back');
    finish(answer);
    await settle(f);
    expect(el.querySelector('.detail')).toBeNull();
    expect(el.querySelector('[role=alert]')).toBeNull();
  });

  it('keeps the error of a resolve off another flag opened meanwhile', async () => {
    const api = fakeApi();
    const answer = later<FraudFlag>();
    api.resolve.mockReturnValue(answer.promise);
    const { f, el } = setup(api);
    await openFirst(f, el);
    type(el, '#fr-note', '555');
    click(el, '.dismiss');
    click(el, '.back');
    await openFirst(f, el);
    answer.reject(new ApiError(0, 'network'));
    await settle(f);
    expect(el.querySelector('.detail')).not.toBeNull();
    expect(el.querySelector('.detail [role=alert]')).toBeNull();
  });

  it('says so when the flag cannot be read again after resolving', async () => {
    const api = fakeApi();
    api.flag.mockResolvedValueOnce(flag).mockRejectedValue(new ApiError(0, 'network'));
    const { f, el } = setup(api);
    await openFirst(f, el);
    type(el, '#fr-note', '555');
    click(el, '.dismiss');
    await settle(f);
    expect(el.querySelector('.resolution')!.textContent).toContain('555');
    expect(el.textContent).toContain('⟦error.network⟧');
  });

  it('shows a value it cannot format as it came', async () => {
    const api = fakeApi();
    api.flag.mockResolvedValue({ ...flag, inputs: { bought_paise: 1.5, quantity_mg: null as unknown as number, limit_mg: 2000 } });
    const { f, el } = setup(api);
    await openFirst(f, el);
    const values = Array.from(el.querySelectorAll('.fact dd'), (d) => d.textContent);
    expect(values).toEqual(['1.5', 'null', '2.000 g']);
  });

  it('still says the limits are saved when only the earlier changes cannot be read', async () => {
    const api = fakeApi();
    api.history.mockResolvedValueOnce([]).mockRejectedValue(new ApiError(0, 'network'));
    const { f, el, seen } = setup(api);
    await settle(f);
    saveLimits(el);
    await settle(f);
    const limits = el.querySelector('.limits')!;
    expect(limits.textContent).toContain('⟦fraud.limits.saved⟧');
    expect(limits.querySelector('.history-error')!.textContent).toContain('⟦error.network⟧');
    expect(limits.querySelectorAll('[role=alert]').length).toBe(1);
    expectAllTranslated(el, seen);
  });

  it('shows that the flags and the limits are loading', async () => {
    const api = fakeApi();
    api.flags.mockReturnValue(new Promise(() => {}));
    api.settings.mockReturnValue(new Promise(() => {}));
    const { f, el, seen } = setup(api);
    f.detectChanges();
    expect(el.querySelectorAll('.loading').length).toBe(2);
    expectAllTranslated(el, seen);
  });

  it('shows why the list or the limits could not be read, and stops loading', async () => {
    const api = fakeApi();
    api.flags.mockRejectedValue(new ApiError(0, 'network'));
    api.settings.mockRejectedValue(new ApiError(0, 'network'));
    const { f, el } = setup(api);
    await settle(f);
    expect(el.querySelectorAll('[role=alert]').length).toBe(2);
    expect(el.querySelector('.loading')).toBeNull();
    expect(el.querySelector('.limits form')).toBeNull();
  });

  it('says a flag that is gone was not found, and stays on the list', async () => {
    const api = fakeApi();
    api.flag.mockRejectedValue(new ApiError(404, 'not_found'));
    const { f, el } = setup(api);
    await openFirst(f, el);
    expect(el.textContent).toContain('⟦fraud.error.notFound⟧');
    expect(el.querySelector('.detail')).toBeNull();
    expect(el.querySelector('[data-flag="11"]')).not.toBeNull();
  });

  it('says when the server refuses the limits', async () => {
    const api = fakeApi();
    api.saveSettings.mockRejectedValue(new ApiError(400, 'bad_request'));
    const { f, el } = setup(api);
    await settle(f);
    saveLimits(el);
    await settle(f);
    expect(el.querySelector('.limits form [role=alert]')!.textContent).toContain('⟦fraud.error.refused⟧');
    expect(el.textContent).not.toContain('⟦fraud.limits.saved⟧');
  });

  it('drops a late answer to an earlier filter', async () => {
    const api = fakeApi();
    const first = later<{ items: FraudFlag[] }>();
    api.flags.mockReturnValueOnce(first.promise).mockResolvedValue({ items: [{ ...flag, uuid: '44' }] });
    const { f, el } = setup(api);
    f.detectChanges();
    choose(el, '#fr-status', 'confirmed');
    await settle(f);
    first.resolve({ items: [flag] });
    await settle(f);
    expect(Array.from(el.querySelectorAll('[data-flag]'), (li) => li.getAttribute('data-flag'))).toEqual(['44']);
  });

  it('sends a signed out visitor to the staff sign in, and back here afterwards', async () => {
    const api = fakeApi();
    const { f, nav } = setup(api, false);
    await settle(f);
    expect(nav).toHaveBeenCalledWith(['/admin/login'], { queryParams: { return: '/admin/fraud' } });
    expect(api.flags).not.toHaveBeenCalled();
    expect(api.settings).not.toHaveBeenCalled();
  });

  it('goes to the staff sign in when the session ends', async () => {
    const api = fakeApi();
    api.resolve.mockRejectedValue(new ApiError(401, 'unauthorized'));
    const { f, el, nav } = setup(api);
    await openFirst(f, el);
    type(el, '#fr-note', '555');
    click(el, '.dismiss');
    await settle(f);
    expect(nav).toHaveBeenCalledWith(['/admin/login'], { queryParams: { return: '/admin/fraud' } });
  });

  it('is reached at admin/fraud and rendered in the browser only', () => {
    expect(routes.some((r) => r.path === 'admin/fraud')).toBe(true);
    expect(serverRoutes.find((r) => r.path === 'admin/fraud')?.renderMode).toBe(RenderMode.Client);
  });
});

describe('FraudApi', () => {
  it('calls the fraud routes as the signed in owner', async () => {
    sessionStorage.clear();
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
    const api = TestBed.inject(FraudApi);
    const http = TestBed.inject(HttpTestingController);
    const expectCall = (method: string, url: string, body: unknown = null) => {
      const req = http.expectOne(url);
      expect(req.request.method).toBe(method);
      expect(req.request.body).toEqual(body);
      expect(req.request.headers.get('Authorization')).toBe('Bearer a');
      req.flush({ items: [] });
    };
    void api.flags({ status: 'open', rule: '', cursor: 'a+b' });
    expectCall('GET', '/v1/admin/fraud/flags?status=open&cursor=a%2Bb');
    void api.flags({ status: '', rule: '' });
    expectCall('GET', '/v1/admin/fraud/flags');
    void api.flag('11');
    expectCall('GET', '/v1/admin/fraud/flags/11');
    void api.resolve('11', 'confirmed', 'n');
    expectCall('POST', '/v1/admin/fraud/flags/11/resolve', { resolution: 'confirmed', note: 'n' });
    void api.settings();
    expectCall('GET', '/v1/admin/fraud/settings');
    void api.saveSettings(settings, 'n');
    expectCall('PUT', '/v1/admin/fraud/settings', { settings, note: 'n' });
    void api.history();
    expectCall('GET', '/v1/admin/fraud/settings/history');
  });
});
