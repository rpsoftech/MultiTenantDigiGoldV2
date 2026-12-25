import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { App } from '../app';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { openShopPanel } from '../platform/shop-panel';
import { ACTING_READY, ACTING_TOKEN } from './acting-messages';
import { ActingPageComponent, platformOrigin, WAIT_MS } from './acting-page.component';
import { ActingSession } from './acting.service';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

const STORED = { access_token: 'own-access', refresh_token: 'own-refresh', subject: { type: 'staff', uuid: 's', role: 'accountant' } };
const PLATFORM = platformOrigin(window.location, 'platform.example')!;

const message = (data: unknown, source: Window | null, origin: string) =>
  window.dispatchEvent(new MessageEvent('message', { data, source, origin }));

/** Another window: the one that opened this page, or the one this page opens. */
function otherWindow(): Window {
  const frame = document.body.appendChild(document.createElement('iframe'));
  return frame.contentWindow!;
}

function configure() {
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [provideRouter([]), provideHttpClient(), provideHttpClientTesting(), markedTranslation(seen)],
  });
  const nav = vi.spyOn(TestBed.inject(Router), 'navigateByUrl').mockResolvedValue(true);
  return { seen, nav, http: TestBed.inject(HttpTestingController) };
}

const flush = async () => {
  for (let i = 0; i < 20; i++) await Promise.resolve();
};

beforeEach(() => {
  sessionStorage.clear();
  localStorage.clear();
});

afterEach(() => {
  Object.defineProperty(window, 'opener', { value: null, writable: true, configurable: true });
  document.querySelectorAll('iframe').forEach((f) => f.remove());
  vi.useRealTimers();
  vi.restoreAllMocks();
});

/** The acting page, opened by `opener`, up to the point where it waits for the token. */
async function openedBy(opener: Window) {
  Object.defineProperty(window, 'opener', { value: opener, writable: true, configurable: true });
  const posted = vi.spyOn(opener, 'postMessage').mockImplementation(() => undefined);
  const t = configure();
  const f = TestBed.createComponent(ActingPageComponent);
  t.http.expectOne('/platform/v1/shop-panel').flush({ platform_domain: 'platform.example' });
  await flush();
  return { ...t, f, posted, acting: TestBed.inject(ActingSession) };
}

async function answer(http: HttpTestingController, seconds = 900) {
  const me = http.expectOne('/v1/auth/me');
  expect(me.request.headers.get('Authorization')).toBe('Bearer dgi_secret');
  me.flush({ subject: { impersonated: true }, expires_in_seconds: seconds });
  await flush();
  http.expectOne('/v1/tenant').flush({ name: 'Shop One' });
  await flush();
}

describe('the acting page', () => {
  it('is rendered in the browser only', () => {
    expect(routes.some((r) => r.path === 'admin/acting')).toBe(true);
    expect(serverRoutes.some((r) => r.path === 'admin/acting')).toBe(true);
  });

  it('takes the token from the window that opened it, at the platform origin only, and once', async () => {
    const opener = otherWindow();
    const { http, posted, acting, nav } = await openedBy(opener);
    expect(posted).toHaveBeenCalledExactlyOnceWith({ type: ACTING_READY }, PLATFORM);

    const data = { type: ACTING_TOKEN, token: 'dgi_secret' };
    message(data, opener, 'https://evil.example');
    message(data, otherWindow(), PLATFORM);
    message(data, null, PLATFORM);
    message({ type: 'something-else', token: 'dgi_secret' }, opener, PLATFORM);
    message({ type: ACTING_TOKEN, token: 'own-access' }, opener, PLATFORM);
    await flush();
    http.expectNone('/v1/auth/me');
    expect(acting.phase()).toBe('none');

    message(data, opener, PLATFORM);
    message({ type: ACTING_TOKEN, token: 'dgi_second' }, opener, PLATFORM);
    await answer(http);
    message({ type: ACTING_TOKEN, token: 'dgi_third' }, opener, PLATFORM);
    await flush();
    http.verify();
    expect(acting.token()).toBe('dgi_secret');
    expect(acting.shop()).toBe('Shop One');
    expect(window.opener).toBeNull();
    expect(nav).toHaveBeenCalledWith('/admin/dashboard', { replaceUrl: true });
    acting.stop();
  });

  it('keeps the token out of storage and leaves a stored staff sign in alone', async () => {
    sessionStorage.setItem('dg.staff.session', JSON.stringify(STORED));
    const opener = otherWindow();
    const { http, acting } = await openedBy(opener);
    message({ type: ACTING_TOKEN, token: 'dgi_secret' }, opener, PLATFORM);
    await answer(http);

    const auth = TestBed.inject(StaffAuthService);
    expect(auth.accessToken()).toBe('dgi_secret');
    expect(auth.refreshToken()).toBeNull();
    expect(auth.role()).toBe('owner');
    auth.set({ ...STORED, access_token: 'another' } as never);
    expect(auth.accessToken()).toBe('dgi_secret');

    const stored = JSON.stringify({ ...sessionStorage }) + JSON.stringify({ ...localStorage }) + document.cookie;
    expect(stored).not.toContain('dgi_');
    expect(window.location.href).not.toContain('dgi_');

    // Over: this page does not go back to the stored sign in, and the stored one is still there.
    auth.clear();
    expect(acting.phase()).toBe('over');
    expect(auth.signedIn()).toBe(false);
    expect(auth.accessToken()).toBeNull();
    expect(JSON.parse(sessionStorage.getItem('dg.staff.session')!)).toEqual(STORED);
  });

  it('asks for nothing without the window that opened it', () => {
    const { http } = configure();
    const f = TestBed.createComponent(ActingPageComponent);
    expect(f.componentInstance.status()).toBe('acting.noOpener');
    http.verify();
  });

  it('stops waiting after a while', async () => {
    vi.useFakeTimers();
    const opener = otherWindow();
    const { http, f } = await openedBy(opener);
    vi.advanceTimersByTime(WAIT_MS);
    message({ type: ACTING_TOKEN, token: 'dgi_secret' }, opener, PLATFORM);
    http.verify();
    expect(f.componentInstance.status()).toBe('acting.noToken');
  });

  it('knows the platform by its domain, with the scheme and port of the shop', () => {
    expect(platformOrigin({ protocol: 'https:', port: '' }, 'platform.example')).toBe('https://platform.example');
    expect(platformOrigin({ protocol: 'http:', port: '8080' }, 'platform.example')).toBe('http://platform.example:8080');
    expect(platformOrigin({ protocol: 'https:', port: '' }, '')).toBeNull();
    expect(platformOrigin({ protocol: 'https:', port: '' }, 'a.example/@evil.example')).toBeNull();
  });
});

describe('the banner while acting', () => {
  async function app(seconds = 900) {
    const t = configure();
    const f = TestBed.createComponent(App);
    const acting = TestBed.inject(ActingSession);
    acting.begin('dgi_secret', 'Shop One', seconds);
    const el = await settle(f);
    return { ...t, f, el, acting };
  }

  it('names the shop and the time left, and End asks the server', async () => {
    const { f, el, http, acting, seen } = await app();
    expect(el.querySelector('.acting')!.textContent).toContain('Shop One');
    expect(el.querySelector('.acting time')!.textContent).toBe('15:00');
    const copy = el.cloneNode(true) as HTMLElement;
    copy.querySelectorAll('[data-value]').forEach((n) => n.remove());
    expectAllTranslated(copy, seen);

    el.querySelector<HTMLButtonElement>('.end-acting')!.click();
    const out = http.expectOne('/v1/auth/logout');
    expect(out.request.headers.get('Authorization')).toBe('Bearer dgi_secret');
    out.flush(null, { status: 204, statusText: 'No Content' });
    await settle(f);
    expect(acting.phase()).toBe('over');
    expect(el.textContent).toContain('acting.ended');
    expect(el.querySelector('router-outlet')).toBeNull();
  });

  it('stays when the server cannot be asked to end', async () => {
    const { f, el, http, acting } = await app();
    el.querySelector<HTMLButtonElement>('.end-acting')!.click();
    http.expectOne('/v1/auth/logout').error(new ProgressEvent('error'));
    await settle(f);
    expect(acting.phase()).toBe('acting');
    expect(el.textContent).toContain('error.network');
    acting.stop();
  });

  it('stops the screens at the time limit and says so', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    const { f, el, acting } = await app(61);
    vi.advanceTimersByTime(2000);
    f.detectChanges();
    expect(el.querySelector('.acting time')!.textContent).toBe('0:59');
    vi.advanceTimersByTime(59_000);
    f.detectChanges();
    expect(acting.token()).toBeNull();
    expect(el.textContent).toContain('acting.expired');
    expect(TestBed.inject(StaffAuthService).signedIn()).toBe(false);
  });

  it('says when an action is refused while acting, and stops when the server ended the session', async () => {
    const { http, acting } = await app();
    const api = TestBed.inject(StaffApi);
    const refused = api.call('POST', '/v1/admin/api-keys', {});
    http.expectOne('/v1/admin/api-keys').flush({ error: { code: 'forbidden' } }, { status: 403, statusText: 'x' });
    await expect(refused).rejects.toMatchObject({ code: 'acting_refused' });

    const gone = api.call('GET', '/v1/admin/pricing');
    http.expectOne('/v1/admin/pricing').flush({ error: { code: 'unauthorized' } }, { status: 401, statusText: 'x' });
    await expect(gone).rejects.toMatchObject({ status: 401 });
    expect(acting.phase()).toBe('over');
    http.verify();
  });

  it('keeps the plain refusal for a staff member', async () => {
    const { http } = configure();
    const refused = TestBed.inject(StaffApi).call('POST', '/v1/admin/api-keys', {});
    http.expectOne('/v1/admin/api-keys').flush({ error: { code: 'forbidden' } }, { status: 403, statusText: 'x' });
    await expect(refused).rejects.toMatchObject({ code: 'forbidden' });
  });
});

describe('opening a shop panel', () => {
  function platformWindow(popup: Window | null) {
    const listeners = new Set<(e: MessageEvent) => void>();
    const fake = {
      location: { protocol: 'https:', port: '' },
      open: vi.fn().mockReturnValue(popup),
      addEventListener: (_: string, l: (e: MessageEvent) => void) => listeners.add(l),
      removeEventListener: (_: string, l: (e: MessageEvent) => void) => listeners.delete(l),
    };
    const say = (data: unknown, source: unknown, origin: string) =>
      [...listeners].forEach((l) => l({ data, source, origin } as MessageEvent));
    return { fake, say, window: fake as unknown as Window };
  }

  it('puts no token in the address and posts it once, to the shop origin, when that window asks', () => {
    const shop = { postMessage: vi.fn() } as unknown as Window;
    const { fake, say, window: w } = platformWindow(shop);
    openShopPanel(w, 'shop.example', () => 'dgi_secret');
    expect(fake.open).toHaveBeenCalledExactlyOnceWith('https://shop.example/admin/acting', '_blank');

    say({ type: ACTING_READY }, shop, 'https://evil.example');
    say({ type: ACTING_READY }, {}, 'https://shop.example');
    say({ type: 'something-else' }, shop, 'https://shop.example');
    expect(shop.postMessage).not.toHaveBeenCalled();

    say({ type: ACTING_READY }, shop, 'https://shop.example');
    say({ type: ACTING_READY }, shop, 'https://shop.example');
    expect(shop.postMessage).toHaveBeenCalledExactlyOnceWith({ type: ACTING_TOKEN, token: 'dgi_secret' }, 'https://shop.example');
  });

  it('posts nothing once the session is over, and says when the window was blocked', () => {
    const shop = { postMessage: vi.fn() } as unknown as Window;
    const { say, window: w } = platformWindow(shop);
    openShopPanel(w, 'shop.example', () => null);
    say({ type: ACTING_READY }, shop, 'https://shop.example');
    expect(shop.postMessage).not.toHaveBeenCalled();
    expect(openShopPanel(platformWindow(null).window, 'shop.example', () => 'dgi_secret')).toBeNull();
  });
});
