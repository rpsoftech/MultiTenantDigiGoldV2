import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Type } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { ApiError } from '../api/api-error';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { AdminsComponent } from './admins.component';
import { PlatformAuditComponent } from './audit.component';
import { PlatformPasswordComponent } from './password.component';
import { PlatformApi } from './platform-api';
import { PlatformAuthService } from './platform-auth.service';
import { PlatformLoginComponent } from './platform-login.component';
import { TenantAppearanceComponent } from './tenant-appearance.component';
import { TenantProvidersComponent } from './tenant-providers.component';
import { TenantComponent } from './tenant.component';
import { TenantsComponent } from './tenants.component';
import { TermsComponent } from './terms.component';
import { TicketsComponent } from './tickets.component';
import { PlatformSession, TenantRecord } from './types';

const PATHS = [
  'platform', 'platform/login', 'platform/admins', 'platform/terms', 'platform/tickets', 'platform/tenants/:tenant',
  'platform/tenants/:tenant/appearance', 'platform/tenants/:tenant/providers', 'platform/password', 'platform/audit',
];
const SESSION: PlatformSession = { access_token: 'dgp_x', access_expires_at: '2027-01-01T00:00:00Z', role: 'god', uuid: 'u' };
const RECORD: TenantRecord = {
  uuid: 't1', name: 'Shop', status: 'active', plan: 'subscription', platform_default: false,
  domains: ['shop.example.com'], created_at: '2026-01-01T00:00:00Z',
};
const GRANT = { uuid: 'i1', access_token: 'dgi_secret', access_expires_at: new Date(Date.now() + 15 * 60_000).toISOString() };

/** A promise the test settles when it chooses. */
function later<T>() {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((r) => (resolve = r));
  return { promise, resolve };
}

function setup<T>(component: Type<T>, api: object, inputs: Record<string, unknown> = {}, signedIn = true, role: 'god' | 'support' = 'god') {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: PlatformApi, useValue: api }, markedTranslation(seen)],
  });
  if (signedIn) TestBed.inject(PlatformAuthService).set({ ...SESSION, role });
  const nav = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const f = TestBed.createComponent(component);
  for (const [k, v] of Object.entries(inputs)) f.componentRef.setInput(k, v);
  return { f, el: f.nativeElement as HTMLElement, seen, nav };
}

const q = <E extends HTMLElement>(el: Element, sel: string) => el.querySelector<E>(sel)!;
const type = (el: Element, sel: string, v: string) => {
  const i = q<HTMLInputElement>(el, sel);
  i.value = v;
  i.dispatchEvent(new Event('input'));
};
const choose = (el: Element, sel: string, v: string) => {
  const i = q<HTMLSelectElement>(el, sel);
  i.value = v;
  i.dispatchEvent(new Event('change'));
};
const submit = (el: Element, sel: string) => q(el, sel).dispatchEvent(new Event('submit'));
const translated = (el: HTMLElement, seen: Set<string>) => {
  const copy = el.cloneNode(true) as HTMLElement;
  copy.querySelectorAll('[data-value]').forEach((n) => n.remove());
  expectAllTranslated(copy, seen);
};

describe('platform routing', () => {
  it('has a browser rendered route for each screen', () => {
    for (const path of PATHS) {
      expect(routes.some((r) => r.path === path)).toBe(true);
      const at = serverRoutes.findIndex((r) => r.path === path);
      expect(at).toBeGreaterThanOrEqual(0);
      expect(at).toBeLessThan(serverRoutes.findIndex((r) => r.path === '**'));
    }
  });

  it('sends a signed out visitor to the platform sign in, and asks for nothing', async () => {
    const api = { terms: vi.fn(), tenants: vi.fn(), tenant: vi.fn(), me: vi.fn(), tickets: vi.fn(), pageConfig: vi.fn(), providerConfigs: vi.fn(), audit: vi.fn() };
    const screens: [Type<unknown>, Record<string, unknown>][] = [
      [TenantsComponent, {}], [TenantComponent, { tenant: 't1' }], [AdminsComponent, {}], [TicketsComponent, {}], [TermsComponent, {}],
      [TenantAppearanceComponent, { tenant: 't1' }], [TenantProvidersComponent, { tenant: 't1' }],
      [PlatformPasswordComponent, {}], [PlatformAuditComponent, {}],
    ];
    for (const [component, inputs] of screens) {
      TestBed.resetTestingModule();
      const { f, nav } = setup(component, api, inputs, false);
      await settle(f);
      expect(nav).toHaveBeenCalledWith(['/platform/login']);
    }
    for (const call of Object.values(api)) expect(call).not.toHaveBeenCalled();
  });
});

describe('PlatformApi', () => {
  function api() {
    sessionStorage.clear();
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    return {
      api: TestBed.inject(PlatformApi),
      auth: TestBed.inject(PlatformAuthService),
      http: TestBed.inject(HttpTestingController),
    };
  }

  it('calls each route with the platform token', () => {
    const { api: a, auth, http } = api();
    auth.set(SESSION);
    const cases: [() => Promise<unknown>, string, string, unknown?][] = [
      [() => a.me(), 'GET', '/auth/me'],
      [() => a.logout(), 'POST', '/auth/logout', {}],
      [() => a.reverify('123456'), 'POST', '/auth/reverify', { code: '123456' }],
      [() => a.admins('u2'), 'GET', '/admins?after=u2'],
      [() => a.changePassword('old', 'new'), 'POST', '/auth/password', { current_password: 'old', new_password: 'new' }],
      [() => a.resetPassword('u2'), 'POST', '/admins/u2/password-reset', {}],
      [() => a.audit('c1'), 'GET', '/audit?after=c1'],
      [() => a.createAdmin('a@b.c', 'support', 'pw'), 'POST', '/admins', { email: 'a@b.c', role: 'support', password: 'pw' }],
      [() => a.setAdminActive('u2', false), 'PATCH', '/admins/u2', { active: false }],
      [() => a.terms(), 'GET', '/terms'],
      [() => a.publishTerms('v1', 'https://x.test/t'), 'POST', '/terms', { version: 'v1', body_url: 'https://x.test/t' }],
      [() => a.tenants(), 'GET', '/tenants'],
      [() => a.tenant('t1'), 'GET', '/tenants/t1'],
      [() => a.setStatus('t1', 'active', '2027-01-31'), 'PUT', '/tenants/t1/status', { status: 'active' }],
      [() => a.setStatus('t1', 'lapsed', '2027-01-31'), 'PUT', '/tenants/t1/status', { status: 'lapsed', export_until: '2027-01-31' }],
      [() => a.setPlan('t1', 'per_transaction'), 'PUT', '/tenants/t1/plan', { plan: 'per_transaction' }],
      [() => a.setPlatformDefault('t1', true), 'PUT', '/tenants/t1/platform-default', { enabled: true }],
      [() => a.impersonate('t1', 'help'), 'POST', '/tenants/t1/impersonations', { reason: 'help' }],
      [() => a.rename('t1', 'New'), 'PUT', '/tenants/t1/name', { name: 'New' }],
      [() => a.addDomain('t1', 'a.example.com'), 'POST', '/tenants/t1/domains', { domain: 'a.example.com' }],
      [() => a.verifyDomain('t1', 'a.example.com'), 'POST', '/tenants/t1/domains/a.example.com/verify', {}],
      [() => a.setPrimaryDomain('t1', 'a.example.com'), 'PUT', '/tenants/t1/domains/a.example.com/primary', {}],
      [() => a.removeDomain('t1', 'a.example.com'), 'DELETE', '/tenants/t1/domains/a.example.com'],
      [() => a.endImpersonation('i1'), 'DELETE', '/impersonations/i1'],
      [() => a.pageConfig('t1'), 'GET', '/tenants/t1/page-config'],
      [() => a.savePageConfig('t1', 2, {}), 'PUT', '/tenants/t1/page-config', { base_version: 2, config: {} }],
      [() => a.pageVersions('t1'), 'GET', '/tenants/t1/page-config/versions'],
      [() => a.pageVersion('t1', 1), 'GET', '/tenants/t1/page-config/versions/1'],
      [() => a.restorePageVersion('t1', 1, 2), 'POST', '/tenants/t1/page-config/versions/1/restore', { base_version: 2 }],
      [() => a.providerConfigs('t1'), 'GET', '/tenants/t1/provider-configs'],
      [() => a.setProviderConfig('t1', 'vendor', 'vendor_platform', { key_id: 'k' }), 'PUT', '/tenants/t1/provider-configs/vendor',
        { provider: 'vendor_platform', credentials: { key_id: 'k' } }],
      [() => a.revokeProviderConfig('t1', 'vendor'), 'DELETE', '/tenants/t1/provider-configs/vendor'],
      [() => a.tickets({ status: 'open', tenant: '', after: '' }), 'GET', '/support/tickets?status=open'],
      [() => a.ticket('k1'), 'GET', '/support/tickets/k1'],
      [() => a.moveTicket('k1', 'closed'), 'POST', '/support/tickets/k1/status', { status: 'closed' }],
    ];
    for (const [run, method, path, body] of cases) {
      // Logout clears the session, so sign in again before each one.
      auth.set(SESSION);
      void run().catch(() => {});
      const req = http.expectOne(`/platform/v1${path}`);
      expect(req.request.method, path).toBe(method);
      expect(req.request.headers.get('Authorization'), path).toBe('Bearer dgp_x');
      if (body !== undefined) expect(req.request.body, path).toEqual(body);
    }
  });

  it('sends the idempotency key with a reply', () => {
    const { api: a, auth, http } = api();
    auth.set(SESSION);
    void a.replyTicket('k1', 'hello', 'key-1').catch(() => {});
    expect(http.expectOne('/platform/v1/support/tickets/k1/replies').request.headers.get('Idempotency-Key')).toBe('key-1');
  });

  it('keeps the session after a wrong code and drops it when the session is gone', async () => {
    const { api: a, auth, http } = api();
    auth.set(SESSION);
    auth.setGrant({ ...GRANT, tenant: 't1' });
    for (const [code, kept] of [['invalid_code', true], ['unauthorized', false]] as const) {
      const p = a.reverify('1');
      http.expectOne('/platform/v1/auth/reverify').flush({ error: { code } }, { status: 401, statusText: 'x' });
      await expect(p).rejects.toBeInstanceOf(ApiError);
      expect(auth.signedIn()).toBe(kept);
      expect(auth.grant() !== null).toBe(kept);
    }
  });

  it('stores the session without recovery codes or the impersonation token', () => {
    const { auth } = api();
    auth.set({ ...SESSION, recovery_codes: ['aaaa-bbbb'] });
    auth.setGrant({ ...GRANT, tenant: 't1' });
    const stored = Object.keys(sessionStorage).map((k) => sessionStorage.getItem(k)).join();
    expect(stored).toContain('dgp_x');
    expect(stored).not.toContain('aaaa-bbbb');
    expect(stored).not.toContain('dgi_secret');
    expect(localStorage.length).toBe(0);
  });
});

describe('platform sign in', () => {
  it('asks for the code after the password and then opens the tenants', async () => {
    const api = {
      login: vi.fn().mockResolvedValue({ mfa: { status: 'required', token: 'dgpm_1' } }),
      verifyCode: vi.fn().mockResolvedValue(undefined),
    };
    const { f, el, seen, nav } = setup(PlatformLoginComponent, api, {}, false);
    await settle(f);
    type(el, '#pf-email', ' a@b.c ');
    type(el, '#pf-password', 'secret');
    submit(el, 'form');
    await settle(f);
    expect(api.login).toHaveBeenCalledWith('a@b.c', 'secret');
    translated(el, seen);
    type(el, '#pf-code', '123456');
    submit(el, 'form');
    await settle(f);
    expect(api.verifyCode).toHaveBeenCalledWith('dgpm_1', '123456', false);
    expect(nav).toHaveBeenCalledWith(['/platform']);
  });

  it('shows the secret on a first sign in, then the recovery codes once', async () => {
    const api = {
      login: vi.fn().mockResolvedValue({ mfa: { status: 'enrollment_required', token: 'dgpm_1' } }),
      setupSecondStep: vi.fn().mockResolvedValue({ secret: 'ABC', otpauth_uri: 'otpauth://totp/x' }),
      confirmSecondStep: vi.fn().mockResolvedValue(['aaaa-bbbb']),
    };
    const { f, el, seen } = setup(PlatformLoginComponent, api, {}, false);
    await settle(f);
    submit(el, 'form');
    await settle(f);
    expect(el.textContent).toContain('ABC');
    translated(el, seen);
    type(el, '#pf-code', '123456');
    submit(el, 'form');
    await settle(f);
    expect(el.textContent).toContain('aaaa-bbbb');
    expect(el.textContent).not.toContain('ABC');
    translated(el, seen);
  });
});

describe('tenants', () => {
  it('lists tenants and onboards one', async () => {
    const api = { tenants: vi.fn().mockResolvedValue({ items: [RECORD] }), onboard: vi.fn().mockResolvedValue(RECORD) };
    const { f, el, seen } = setup(TenantsComponent, api);
    await settle(f);
    expect(el.querySelector('[data-row="t1"]')!.textContent).toContain('Shop');
    translated(el, seen);

    submit(el, '.onboard');
    await settle(f);
    expect(api.onboard).not.toHaveBeenCalled();

    type(el, '#on-name', 'New');
    type(el, '#on-domain', 'new.example.com');
    type(el, '#on-owner_email', 'o@example.com');
    type(el, '#on-owner_password', 'a long first password');
    submit(el, '.onboard');
    await settle(f);
    expect(api.onboard).toHaveBeenCalledWith({
      name: 'New', domain: 'new.example.com', owner_email: 'o@example.com', owner_password: 'a long first password',
      plan: 'subscription',
    });
    expect(q<HTMLInputElement>(el, '#on-owner_password').value).toBe('');
    translated(el, seen);
  });

  it('sets status, then starts and ends an impersonation', async () => {
    const api = {
      tenant: vi.fn().mockResolvedValue(RECORD),
      setStatus: vi.fn().mockResolvedValue({ ...RECORD, status: 'lapsed', export_until: '2027-01-31' }),
      impersonate: vi.fn().mockRejectedValueOnce(new ApiError(403, 'reverify_required')).mockResolvedValue(GRANT),
      reverify: vi.fn().mockResolvedValue({ reverified_until: '2026-01-01T00:05:00Z' }),
      endImpersonation: vi.fn().mockResolvedValue(undefined),
    };
    const { f, el, seen } = setup(TenantComponent, api, { tenant: 't1' });
    await settle(f);
    translated(el, seen);

    choose(el, '#tn-status', 'lapsed');
    await settle(f);
    submit(el, '.status');
    await settle(f);
    expect(api.setStatus).not.toHaveBeenCalled();
    type(el, '#tn-until', '2027-01-31');
    submit(el, '.status');
    await settle(f);
    expect(api.setStatus).toHaveBeenCalledWith('t1', 'lapsed', '2027-01-31');

    type(el, '#tn-reason', 'price setup');
    submit(el, '.impersonate');
    await settle(f);
    expect(el.textContent).toContain('⟦error.platformReverify⟧');
    type(el, '#rv-code', '123456');
    submit(el, '.reverify');
    await settle(f);
    expect(api.reverify).toHaveBeenCalledWith('123456');
    submit(el, '.impersonate');
    await settle(f);
    expect(el.textContent).toContain('dgi_secret');
    translated(el, seen);

    q(el, '.end').click();
    await settle(f);
    expect(api.endImpersonation).toHaveBeenCalledWith('i1');
    expect(el.textContent).not.toContain('dgi_secret');
  });
});

describe('tenant name and domains', () => {
  const stamp = '2026-01-01T00:00:00Z';
  const first = { domain: 'shop.example.com', primary: true, verified_at: stamp };
  const added = { domain: 'new.example.com', primary: false, verified_at: null };
  const record = (...domain_records: TenantRecord['domain_records'] & object): TenantRecord =>
    ({ ...RECORD, domains: domain_records.map((d) => d.domain), domain_records });

  it('renames, adds, verifies, makes primary and removes only after a second click', async () => {
    const api = {
      tenant: vi.fn().mockResolvedValue(record(first)),
      rename: vi.fn().mockResolvedValue({ ...record(first), name: 'Renamed' }),
      addDomain: vi.fn().mockResolvedValue(record(first, added)),
      verifyDomain: vi.fn().mockRejectedValueOnce(new ApiError(409, 'domain_not_pointing'))
        .mockResolvedValue(record(first, { ...added, verified_at: stamp })),
      setPrimaryDomain: vi.fn().mockResolvedValue(
        record({ ...added, primary: true, verified_at: stamp }, { ...first, primary: false })),
      removeDomain: vi.fn().mockResolvedValue(record({ ...added, primary: true, verified_at: stamp })),
    };
    const { f, el, seen } = setup(TenantComponent, api, { tenant: 't1' });
    await settle(f);
    const row = (domain: string) => q<HTMLElement>(el, `[data-domain="${domain}"]`);
    // The only, primary domain offers nothing.
    expect(row('shop.example.com').querySelector('button')).toBeNull();

    type(el, '#tn-name', ' Renamed ');
    submit(el, '.rename');
    await settle(f);
    expect(api.rename).toHaveBeenCalledWith('t1', 'Renamed');
    expect(el.querySelector('h1')!.textContent).toContain('Renamed');

    submit(el, '.add-domain');
    await settle(f);
    expect(api.addDomain).not.toHaveBeenCalled();
    type(el, '#tn-new-domain', 'new.example.com');
    submit(el, '.add-domain');
    await settle(f);
    expect(api.addDomain).toHaveBeenCalledWith('t1', 'new.example.com');
    expect(q<HTMLInputElement>(el, '#tn-new-domain').value).toBe('');
    expect(row('new.example.com').querySelector('.make-primary')).toBeNull();
    translated(el, seen);

    q(row('new.example.com'), '.verify').click();
    await settle(f);
    expect(el.textContent).toContain('⟦error.domainNotPointing⟧');
    q(row('new.example.com'), '.verify').click();
    await settle(f);
    q(row('new.example.com'), '.make-primary').click();
    await settle(f);
    expect(api.setPrimaryDomain).toHaveBeenCalledWith('t1', 'new.example.com');

    q(row('shop.example.com'), '.remove').click();
    await settle(f);
    expect(api.removeDomain).not.toHaveBeenCalled();
    translated(el, seen);
    q(row('shop.example.com'), '.confirm-remove').click();
    await settle(f);
    expect(api.removeDomain).toHaveBeenCalledWith('t1', 'shop.example.com');
    expect(el.querySelector('[data-domain="shop.example.com"]')).toBeNull();
  });

  it('is offered to god users only', async () => {
    const { f, el } = setup(TenantComponent, { tenant: vi.fn().mockResolvedValue(record(first)) }, { tenant: 't1' }, true, 'support');
    await settle(f);
    expect(el.querySelector('.rename')).toBeNull();
    expect(el.querySelector('.domains')).toBeNull();
  });
});

describe('tenant appearance and providers', () => {
  it('saves a config over the live version, and refuses text that is not JSON', async () => {
    const version = { version: 3, live: true, config: { a: 1 } };
    const api = {
      pageConfig: vi.fn().mockResolvedValue(version),
      pageVersions: vi.fn().mockResolvedValue([version]),
      savePageConfig: vi.fn().mockResolvedValue({ ...version, version: 4 }),
    };
    const { f, el, seen } = setup(TenantAppearanceComponent, api, { tenant: 't1' });
    await settle(f);
    translated(el, seen);
    type(el, '#ap-json', '{');
    q(el, '.save').click();
    await settle(f);
    expect(api.savePageConfig).not.toHaveBeenCalled();
    type(el, '#ap-json', '{"a":2}');
    q(el, '.save').click();
    await settle(f);
    expect(api.savePageConfig).toHaveBeenCalledWith('t1', 3, { a: 2 });
    translated(el, seen);
  });

  it('stores vendor credentials and empties the fields', async () => {
    const stored = { kind: 'vendor', provider: 'vendor_platform', status: 'active', hint: '1234', rotated_at: '2026-01-01T00:00:00Z' };
    const api = {
      providerConfigs: vi.fn().mockResolvedValue([]),
      setProviderConfig: vi.fn().mockResolvedValue(stored),
      revokeProviderConfig: vi.fn().mockResolvedValue({ ...stored, status: 'revoked' }),
    };
    const { f, el, seen } = setup(TenantProvidersComponent, api, { tenant: 't1' });
    await settle(f);
    type(el, '#pv-key_id', 'k');
    type(el, '#pv-secret', 's');
    submit(el, 'form');
    await settle(f);
    expect(api.setProviderConfig).toHaveBeenCalledWith('t1', 'vendor', 'vendor_platform', { key_id: 'k', secret: 's' });
    expect(q<HTMLInputElement>(el, '#pv-secret').value).toBe('');
    translated(el, seen);
    q(el, '.revoke').click();
    await settle(f);
    expect(api.revokeProviderConfig).toHaveBeenCalledWith('t1', 'vendor');
    translated(el, seen);
  });
});

describe('platform accounts and tickets', () => {
  it('creates and deactivates an account', async () => {
    const account = { uuid: 'u2', email: 'a@b.c', role: 'support', active: true, two_factor: false, created_at: '' };
    const api = {
      me: vi.fn().mockResolvedValue({ uuid: 'u', email: 'g@b.c', role: 'god', reverified: false }),
      admins: vi.fn().mockResolvedValue({ items: [account] }),
      createAdmin: vi.fn().mockResolvedValue(account),
      setAdminActive: vi.fn().mockResolvedValue(undefined),
    };
    const { f, el, seen } = setup(AdminsComponent, api);
    await settle(f);
    translated(el, seen);
    type(el, '#ad-email', 'new@b.c');
    type(el, '#ad-password', 'a long password');
    submit(el, '.new-admin');
    await settle(f);
    expect(api.createAdmin).toHaveBeenCalledWith('new@b.c', 'support', 'a long password');
    expect(q<HTMLInputElement>(el, '#ad-password').value).toBe('');
    q(el, '.toggle').click();
    await settle(f);
    expect(api.setAdminActive).toHaveBeenCalledWith('u2', false);
  });

  it('opens a ticket of one tenant, replies and closes it', async () => {
    const ticket = {
      uuid: 'k1', tenant_uuid: 't1', subject: 'Help', status: 'open', last_activity_at: '2026-01-01T00:00:00Z',
      messages: [{ uuid: 'm1', author_type: 'tenant_staff', body: 'hi', created_at: '2026-01-01T00:00:00Z' }],
    };
    const api = {
      tickets: vi.fn().mockResolvedValue({ items: [ticket] }),
      ticket: vi.fn().mockResolvedValue(ticket),
      replyTicket: vi.fn().mockRejectedValueOnce(new ApiError(0, 'network')).mockResolvedValue(ticket),
      moveTicket: vi.fn().mockResolvedValue({ ...ticket, status: 'closed' }),
    };
    const { f, el, seen } = setup(TicketsComponent, api, { tenant: 't1' });
    await settle(f);
    expect(api.tickets).toHaveBeenCalledWith({ status: '', tenant: 't1', after: '' });
    q(el, '.view').click();
    await settle(f);
    translated(el, seen);
    type(el, '#tk-body', 'answer');
    submit(el, '.reply');
    await settle(f);
    submit(el, '.reply');
    await settle(f);
    // A retry of the same text is the same reply.
    expect(api.replyTicket.mock.calls[0]).toEqual(api.replyTicket.mock.calls[1]);
    q(el, '[data-move="closed"]').click();
    await settle(f);
    expect(api.moveTicket).toHaveBeenCalledWith('k1', 'closed');
  });
});

describe('impersonation', () => {
  const api = () => ({ tenant: vi.fn().mockImplementation(async (uuid: string) => ({ ...RECORD, uuid, name: uuid })) });

  it('is offered to god users only', async () => {
    const { f, el } = setup(TenantComponent, api(), { tenant: 't1' }, true, 'support');
    await settle(f);
    expect(el.querySelector('h1')!.textContent).toContain('t1');
    expect(el.querySelector('.impersonate')).toBeNull();
    expect(el.querySelector('.reverify')).toBeNull();
  });

  it('can be seen and ended from any platform screen, also when the server already ended it', async () => {
    const tickets = {
      tickets: vi.fn().mockResolvedValue({ items: [] }),
      endImpersonation: vi.fn().mockRejectedValue(new ApiError(404, 'not_found')),
    };
    const { f, el, seen } = setup(TicketsComponent, tickets);
    TestBed.inject(PlatformAuthService).setGrant({ ...GRANT, tenant: 't1' });
    await settle(f);
    expect(el.querySelector('.grant')).not.toBeNull();
    expect(el.textContent).not.toContain('dgi_secret');
    translated(el, seen);
    q(el, '.end').click();
    await settle(f);
    expect(tickets.endImpersonation).toHaveBeenCalledWith('i1');
    expect(el.querySelector('.grant')).toBeNull();
  });

  it('keeps a grant that ends further off than one timer can wait', () => {
    vi.useFakeTimers();
    try {
      sessionStorage.clear();
      TestBed.configureTestingModule({});
      const auth = TestBed.inject(PlatformAuthService);
      const wait = 0x7fffffff + 1000;
      auth.setGrant({ ...GRANT, access_expires_at: new Date(Date.now() + wait).toISOString(), tenant: 't1' });
      vi.advanceTimersByTime(wait - 1);
      expect(auth.grant()).not.toBeNull();
      vi.advanceTimersByTime(1);
      expect(auth.grant()).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('forgets the token once it expires', () => {
    vi.useFakeTimers();
    try {
      sessionStorage.clear();
      TestBed.configureTestingModule({});
      const auth = TestBed.inject(PlatformAuthService);
      auth.setGrant({ ...GRANT, access_expires_at: new Date(Date.now() - 1).toISOString(), tenant: 't1' });
      expect(auth.grant()).toBeNull();
      auth.setGrant({ ...GRANT, access_expires_at: new Date(Date.now() + 1000).toISOString(), tenant: 't1' });
      vi.advanceTimersByTime(999);
      expect(auth.grant()).not.toBeNull();
      vi.advanceTimersByTime(1);
      expect(auth.grant()).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });
});

describe('platform screens under slow or failed requests', () => {
  it('shows the tenant in the address, not one that answers late', async () => {
    const first = later<TenantRecord>();
    const api = { tenant: vi.fn().mockReturnValueOnce(first.promise).mockResolvedValue({ ...RECORD, uuid: 't2', name: 'Second' }) };
    const { f, el } = setup(TenantComponent, api, { tenant: 't1' });
    await settle(f);
    f.componentRef.setInput('tenant', 't2');
    await settle(f);
    first.resolve(RECORD);
    await settle(f);
    expect(api.tenant).toHaveBeenLastCalledWith('t2');
    expect(el.querySelector('h1')!.textContent).toContain('Second');
  });

  it('loads the tickets again when the tenant filter changes', async () => {
    const api = { tickets: vi.fn().mockResolvedValue({ items: [] }) };
    const { f } = setup(TicketsComponent, api, { tenant: 't1' });
    await settle(f);
    f.componentRef.setInput('tenant', undefined);
    await settle(f);
    expect(api.tickets).toHaveBeenLastCalledWith({ status: '', tenant: '', after: '' });
  });

  it('shows the ticket chosen last when an earlier one answers late', async () => {
    const ticket = (uuid: string) => ({
      uuid, tenant_uuid: 't1', subject: uuid, status: 'open', last_activity_at: '2026-01-01T00:00:00Z', messages: [],
    });
    const slow = later<unknown>();
    const api = {
      tickets: vi.fn().mockResolvedValue({ items: [ticket('k1'), ticket('k2')] }),
      ticket: vi.fn().mockReturnValueOnce(slow.promise).mockResolvedValue(ticket('k2')),
    };
    const { f, el } = setup(TicketsComponent, api);
    await settle(f);
    q(el, '[data-row="k1"] .view').click();
    q(el, '[data-row="k2"] .view').click();
    await settle(f);
    slow.resolve(ticket('k1'));
    await settle(f);
    expect(el.querySelector('.thread h2')!.textContent).toContain('k2');
  });

  it('shows the page version chosen last when an earlier one answers late', async () => {
    const version = (n: number) => ({ version: n, live: n === 3, config: { n } });
    const slow = later<unknown>();
    const api = {
      pageConfig: vi.fn().mockResolvedValue(version(3)),
      pageVersions: vi.fn().mockResolvedValue([version(3), version(2), version(1)]),
      pageVersion: vi.fn().mockReturnValueOnce(slow.promise).mockResolvedValue(version(2)),
    };
    const { f, el } = setup(TenantAppearanceComponent, api, { tenant: 't1' });
    await settle(f);
    q(el, '[data-version="1"] .view').click();
    q(el, '[data-version="2"] .view').click();
    await settle(f);
    slow.resolve(version(1));
    await settle(f);
    expect(el.querySelectorAll('pre').length).toBe(1);
    expect(q(el, '[data-version="2"] pre').textContent).toContain('"n": 2');
  });

  it('sends one request for a double click', async () => {
    const slow = later<TenantRecord>();
    const api = { tenant: vi.fn().mockResolvedValue(RECORD), setPlan: vi.fn().mockReturnValue(slow.promise) };
    const { f, el } = setup(TenantComponent, api, { tenant: 't1' });
    await settle(f);
    submit(el, '.plan');
    submit(el, '.plan');
    expect(api.setPlan).toHaveBeenCalledTimes(1);
    slow.resolve(RECORD);
    await settle(f);
  });

  it('shows a support user the refusal of the accounts list', async () => {
    const api = {
      me: vi.fn().mockResolvedValue({ uuid: 'u', email: 's@b.c', role: 'support', reverified: false }),
      admins: vi.fn().mockRejectedValue(new ApiError(403, 'forbidden')),
    };
    const { f, el } = setup(AdminsComponent, api, {}, true, 'support');
    await settle(f);
    expect(el.textContent).toContain('⟦error.platformGodOnly⟧');
    expect(el.querySelector('.new-admin')).toBeNull();
  });

  it('empties passwords and codes after a refusal', async () => {
    const refused = () => vi.fn().mockRejectedValue(new ApiError(400, 'weak_password'));
    const login = setup(PlatformLoginComponent, { login: refused() }, {}, false);
    await settle(login.f);
    type(login.el, '#pf-password', 'secret');
    submit(login.el, 'form');
    await settle(login.f);
    expect(q<HTMLInputElement>(login.el, '#pf-password').value).toBe('');

    TestBed.resetTestingModule();
    const code = setup(PlatformLoginComponent, {
      login: vi.fn().mockResolvedValue({ mfa: { status: 'required', token: 't' } }), verifyCode: refused(),
    }, {}, false);
    await settle(code.f);
    submit(code.el, 'form');
    await settle(code.f);
    type(code.el, '#pf-code', '123456');
    submit(code.el, 'form');
    await settle(code.f);
    expect(q<HTMLInputElement>(code.el, '#pf-code').value).toBe('');

    TestBed.resetTestingModule();
    const admins = setup(AdminsComponent, {
      me: vi.fn().mockResolvedValue({ uuid: 'u', email: 'g@b.c', role: 'god', reverified: false }),
      admins: vi.fn().mockResolvedValue({ items: [] }), createAdmin: refused(),
    });
    await settle(admins.f);
    type(admins.el, '#ad-email', 'new@b.c');
    type(admins.el, '#ad-password', 'short');
    submit(admins.el, '.new-admin');
    await settle(admins.f);
    expect(q<HTMLInputElement>(admins.el, '#ad-password').value).toBe('');
    expect(q<HTMLInputElement>(admins.el, '#ad-email').value).toBe('new@b.c');

    TestBed.resetTestingModule();
    const tenants = setup(TenantsComponent, { tenants: vi.fn().mockResolvedValue({ items: [] }), onboard: refused() });
    await settle(tenants.f);
    for (const field of ['name', 'domain', 'owner_email', 'owner_password']) type(tenants.el, '#on-' + field, 'x');
    submit(tenants.el, '.onboard');
    await settle(tenants.f);
    expect(q<HTMLInputElement>(tenants.el, '#on-owner_password').value).toBe('');
    expect(q<HTMLInputElement>(tenants.el, '#on-name').value).toBe('x');

    TestBed.resetTestingModule();
    const providers = setup(
      TenantProvidersComponent, { providerConfigs: vi.fn().mockResolvedValue([]), setProviderConfig: refused() }, { tenant: 't1' },
    );
    await settle(providers.f);
    type(providers.el, '#pv-key_id', 'k');
    type(providers.el, '#pv-secret', 's');
    submit(providers.el, 'form');
    await settle(providers.f);
    expect(q<HTMLInputElement>(providers.el, '#pv-secret').value).toBe('');
    expect(q<HTMLInputElement>(providers.el, '#pv-key_id').value).toBe('k');
  });
});

describe('platform KYC terms', () => {
  const V1 = { version: 'v1', body_url: 'https://example.com/terms', published_at: '2026-12-01T00:00:00Z' };

  it('publishes only after the confirm step', async () => {
    const api = { terms: vi.fn().mockResolvedValue({ items: [V1] }), publishTerms: vi.fn().mockResolvedValue(V1) };
    const { f, el, seen } = setup(TermsComponent, api);
    await settle(f);
    type(el, '#tm-version', ' v2 ');
    type(el, '#tm-url', 'https://example.com/terms-2');
    submit(el, 'form.new-terms');
    await settle(f);
    expect(api.publishTerms).not.toHaveBeenCalled();
    translated(el, seen);

    q(el, 'button.no').click();
    await settle(f);
    expect(el.querySelector('button.yes')).toBeNull();
    submit(el, 'form.new-terms');
    await settle(f);
    q(el, 'button.yes').click();
    await settle(f);
    expect(api.publishTerms).toHaveBeenCalledWith('v2', 'https://example.com/terms-2');
    expect(q<HTMLInputElement>(el, '#tm-version').value).toBe('');
    expect(el.querySelector('[role="status"]')).not.toBeNull();
  });

  it('asks to confirm again after a value changes, and keeps the values when the server refuses', async () => {
    const api = {
      terms: vi.fn().mockResolvedValue({ items: [] }),
      publishTerms: vi.fn().mockRejectedValue(new ApiError(409, 'terms_exists')),
    };
    const { f, el } = setup(TermsComponent, api);
    await settle(f);
    type(el, '#tm-version', 'v1');
    type(el, '#tm-url', 'https://example.com/terms');
    submit(el, 'form.new-terms');
    await settle(f);
    type(el, '#tm-version', 'v3');
    await settle(f);
    expect(el.querySelector('button.yes')).toBeNull();
    submit(el, 'form.new-terms');
    await settle(f);
    q(el, 'button.yes').click();
    await settle(f);
    expect(el.textContent).toContain('error.platformTermsExists');
    expect(q<HTMLInputElement>(el, '#tm-version').value).toBe('v3');
  });
});

describe('platform passwords and audit', () => {
  const ME = { uuid: 'u', email: 'boss@platform.test', role: 'god', reverified: true, password_change_required: false };
  const ACCOUNTS = [
    { uuid: 'u', email: 'boss@platform.test', role: 'god', active: true, two_factor: true, created_at: '2026-01-01T00:00:00Z' },
    { uuid: 'u2', email: 'other@platform.test', role: 'god', active: true, two_factor: true, created_at: '2026-01-01T00:00:00Z' },
  ];

  it('says when the password has to change, checks the two new ones and sends the change', async () => {
    const api = {
      me: vi.fn().mockResolvedValue({ ...ME, password_change_required: true }),
      changePassword: vi.fn().mockResolvedValue(undefined),
    };
    const { f, el, seen } = setup(PlatformPasswordComponent, api);
    await settle(f);
    expect(el.querySelector('.forced')).not.toBeNull();

    type(el, '#pp-current', 'temporary-one');
    type(el, '#pp-new', 'a new long password');
    type(el, '#pp-again', 'a different password');
    submit(el, 'form.new-password');
    await settle(f);
    expect(api.changePassword).not.toHaveBeenCalled();
    expect(el.textContent).toContain('error.passwordMismatch');

    type(el, '#pp-again', 'a new long password');
    submit(el, 'form.new-password');
    await settle(f);
    expect(api.changePassword).toHaveBeenCalledExactlyOnceWith('temporary-one', 'a new long password');
    expect(el.querySelector('.forced')).toBeNull();
    expect(q<HTMLInputElement>(el, '#pp-current').value).toBe('');
    translated(el, seen);
  });

  it('sends a user who has to change the password to that screen', async () => {
    const api = { tenants: vi.fn().mockRejectedValue(new ApiError(403, 'password_change_required')) };
    const { f, nav } = setup(TenantsComponent, api);
    await settle(f);
    expect(nav).toHaveBeenCalledWith(['/platform/password']);
  });

  it('resets another account after a second click and shows the temporary password until it is saved', async () => {
    const api = {
      me: vi.fn().mockResolvedValue(ME),
      admins: vi.fn().mockResolvedValue({ items: ACCOUNTS }),
      resetPassword: vi.fn().mockResolvedValue({ temporary_password: 'shown-only-once' }),
    };
    const { f, el } = setup(AdminsComponent, api);
    await settle(f);
    expect(el.querySelector('[data-row="u"] .reset')).toBeNull();
    q(el, '[data-row="u2"] .reset').click();
    await settle(f);
    expect(api.resetPassword).not.toHaveBeenCalled();
    q(el, '[data-row="u2"] .confirm-reset').click();
    await settle(f);
    expect(api.resetPassword).toHaveBeenCalledExactlyOnceWith('u2');
    expect(el.querySelector('app-shown-once')!.textContent).toContain('shown-only-once');
    q(el, 'app-shown-once .stored').click();
    await settle(f);
    expect(el.textContent).not.toContain('shown-only-once');
  });

  it('opens the shop panel on the verified primary domain only, without the token in the address', async () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null);
    for (const [verified, offered] of [[null, false], ['2026-01-01T00:00:00Z', true]] as const) {
      TestBed.resetTestingModule();
      const record = { ...RECORD, domain_records: [{ domain: 'shop.example.com', primary: true, verified_at: verified }] };
      const { f, el, seen } = setup(TenantComponent, { tenant: vi.fn().mockResolvedValue(record) }, { tenant: 't1' });
      TestBed.inject(PlatformAuthService).setGrant({ ...GRANT, tenant: 't1' });
      await settle(f);
      expect(el.querySelector('.open-panel') !== null).toBe(offered);
      if (!offered) continue;
      q(el, '.open-panel').click();
      await settle(f);
      expect(open).toHaveBeenCalledExactlyOnceWith(expect.stringMatching(/^https?:\/\/shop\.example\.com(:\d+)?\/admin\/acting$/), '_blank');
      expect(el.textContent).toContain('error.popupBlocked');
      translated(el, seen);
    }
    open.mockRestore();
    TestBed.inject(PlatformAuthService).clear();
  });

  it('lists the audit trail and shows more of it', async () => {
    const start = {
      at: '2026-12-01T10:00:00Z', action: 'impersonation_start', actor: 'boss@platform.test',
      shop: { uuid: 't1', name: 'Shop One' }, detail: { reason: 'they asked' },
    };
    const change = { at: '2026-12-01T09:00:00Z', action: 'page_config.save', actor: 'boss@platform.test' };
    const api = {
      audit: vi.fn().mockResolvedValueOnce({ items: [start], next: 'c1' }).mockResolvedValueOnce({ items: [change] }),
    };
    const { f, el, seen } = setup(PlatformAuditComponent, api);
    await settle(f);
    expect(el.textContent).toContain('platform.audit.action.impersonation_start');
    expect(el.textContent).toContain('Shop One');
    expect(el.textContent).toContain('they asked');
    q(el, '.more').click();
    await settle(f);
    expect(api.audit).toHaveBeenLastCalledWith('c1');
    expect(el.querySelectorAll('.trail li')).toHaveLength(2);
    expect(el.textContent).toContain('page_config.save');
    expect(el.querySelector('.more')).toBeNull();
    translated(el, seen);
  });
});
