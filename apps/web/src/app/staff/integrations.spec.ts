import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Type } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { ApiError } from '../api/api-error';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { EN } from '../i18n/en';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { ApiKeysComponent } from './api-keys.component';
import { IntegrationsApi } from './integrations-api';
import { ApiKey, ProviderConfig, WebhookDelivery, WebhookEndpoint } from './integrations-types';
import { credentialsFrom, PROVIDERS } from './provider-fields';
import { ProviderConfigsComponent } from './provider-configs.component';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';
import { WebhooksComponent } from './webhooks.component';

const session = () =>
  TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });

function setup<T>(component: Type<T>, api: object, signedIn = true) {
  sessionStorage.clear();
  const seen = new Set<string>();
  const staff = { logout: vi.fn().mockResolvedValue(undefined) };
  TestBed.configureTestingModule({
    providers: [
      provideRouter([]), { provide: IntegrationsApi, useValue: api }, { provide: StaffApi, useValue: staff },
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
const choose = (el: Element, sel: string, v: string) => {
  const i = q<HTMLSelectElement>(el, sel);
  i.value = v;
  i.dispatchEvent(new Event('change'));
};
const submit = (form: Element) => form.dispatchEvent(new Event('submit'));
/** Names, addresses and keys are the shop's own data: they are marked, and left out of the translation check. */
const translated = (el: HTMLElement, seen: Set<string>) => {
  const copy = el.cloneNode(true) as HTMLElement;
  copy.querySelectorAll('[data-value]').forEach((n) => n.remove());
  expectAllTranslated(copy, seen);
};

describe('integration screens routing', () => {
  it('has a browser rendered route for each screen', () => {
    for (const path of ['admin/provider-configs', 'admin/webhooks', 'admin/api-keys']) {
      expect(routes.some((r) => r.path === path)).toBe(true);
      expect(serverRoutes.find((r) => r.path === path)?.renderMode).toBeDefined();
      expect(serverRoutes.findIndex((r) => r.path === path)).toBeLessThan(serverRoutes.findIndex((r) => r.path === '**'));
    }
  });

  it('sends a signed out visitor to the staff sign in, and asks for nothing', async () => {
    const api = { providerConfigs: vi.fn(), apiKeys: vi.fn(), webhooks: vi.fn(), deliveries: vi.fn() };
    const screens: [Type<unknown>, string][] = [
      [ProviderConfigsComponent, '/admin/provider-configs'], [ApiKeysComponent, '/admin/api-keys'],
      [WebhooksComponent, '/admin/webhooks'],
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

describe('IntegrationsApi', () => {
  function http() {
    sessionStorage.clear();
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    session();
    return { api: TestBed.inject(IntegrationsApi), http: TestBed.inject(HttpTestingController) };
  }

  it('calls the routes of the contract with the staff token', async () => {
    const { api, http: h } = http();
    const calls: [() => Promise<unknown>, string, string, unknown][] = [
      [() => api.providerConfigs(), 'GET', '/v1/admin/provider-configs', null],
      [() => api.setProviderConfig('erp', 'jwelly', { api_key: 'k' }), 'PUT', '/v1/admin/provider-configs/erp',
        { provider: 'jwelly', credentials: { api_key: 'k' } }],
      [() => api.revokeProviderConfig('erp'), 'DELETE', '/v1/admin/provider-configs/erp', null],
      [() => api.apiKeys(), 'GET', '/v1/admin/api-keys', null],
      [() => api.createApiKey('n', ['webhooks:read']), 'POST', '/v1/admin/api-keys', { name: 'n', scopes: ['webhooks:read'] }],
      [() => api.revokeApiKey('k1'), 'DELETE', '/v1/admin/api-keys/k1', null],
      [() => api.webhooks(), 'GET', '/v1/admin/webhooks', null],
      [() => api.createWebhook({ url: 'u', description: '', event_types: [] }), 'POST', '/v1/admin/webhooks',
        { url: 'u', description: '', event_types: [] }],
      [() => api.updateWebhook('w1', { status: 'disabled' }), 'PATCH', '/v1/admin/webhooks/w1', { status: 'disabled' }],
      [() => api.deleteWebhook('w1'), 'DELETE', '/v1/admin/webhooks/w1', null],
      [() => api.rotateWebhookSecret('w1'), 'POST', '/v1/admin/webhooks/w1/rotate-secret', null],
      [() => api.testWebhook('w1'), 'POST', '/v1/admin/webhooks/w1/test', null],
      [() => api.deliveries('', ''), 'GET', '/v1/admin/webhook-deliveries', null],
      [() => api.deliveries('w1', 'failed'), 'GET', '/v1/admin/webhook-deliveries?endpoint=w1&status=failed', null],
      [() => api.delivery('d1'), 'GET', '/v1/admin/webhook-deliveries/d1', null],
      [() => api.resendDelivery('d1'), 'POST', '/v1/admin/webhook-deliveries/d1/resend', null],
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
    h.verify();
  });
});

describe('provider fields', () => {
  it('sends only filled fields, and nothing when a required one is blank', () => {
    const smtp = PROVIDERS.email['smtp'];
    expect(credentialsFrom(smtp, { host: ' mail.example ', from: 'a@b.example', port: '', stray: 'x' }))
      .toEqual({ host: 'mail.example', from: 'a@b.example' });
    expect(credentialsFrom(smtp, { host: 'mail.example', from: '  ' })).toBeNull();
  });

  it('hides every secret field', () => {
    const open = Object.values(PROVIDERS).flatMap((p) => Object.values(p).flat()).filter((f) => !f.secret).map((f) => f.name);
    expect(open.sort()).toEqual(['base_url', 'base_url', 'from', 'host', 'key_id', 'key_id', 'phone_number_id', 'port', 'username']);
  });
});

const razorpay: ProviderConfig = {
  uuid: 'p1', kind: 'payment', provider: 'razorpay', status: 'active', hint: '****9f3a', version: 1,
  rotated_at: '2026-12-01T10:00:00Z',
};
const kind = (el: HTMLElement, k: string) => q(el, `[data-kind=${k}]`);

describe('ProviderConfigsComponent', () => {
  it('shows the masked slot and empty fields, stores new values and forgets them', async () => {
    const api = {
      providerConfigs: vi.fn().mockResolvedValue([razorpay]),
      setProviderConfig: vi.fn().mockResolvedValue({ ...razorpay, hint: '****zz11', version: 2 }),
    };
    const { f, el, seen } = setup(ProviderConfigsComponent, api);
    await settle(f);
    const pay = kind(el, 'payment');
    expect(pay.textContent).toContain('****9f3a');
    for (const i of Array.from(pay.querySelectorAll('input'))) expect(i.value).toBe('');
    expect(q<HTMLInputElement>(pay, '#payment-key_secret').type).toBe('password');
    expect(q(kind(el, 'sms'), 'p:not(.state)').textContent).toContain('⟦providers.none⟧');
    expect(kind(el, 'sms').querySelector('form')).toBeNull();

    type(el, '#payment-key_id', 'rzp_id');
    type(el, '#payment-key_secret', 'very-secret');
    submit(q(pay, 'form'));
    await settle(f);
    expect(api.setProviderConfig).toHaveBeenCalledWith('payment', 'razorpay', { key_id: 'rzp_id', key_secret: 'very-secret' });
    for (const i of Array.from(pay.querySelectorAll('input'))) expect(i.value).toBe('');
    expect(el.innerHTML).not.toContain('very-secret');
    expect(pay.textContent).toContain('****zz11');
    expect(pay.textContent).toContain('⟦providers.saved⟧');
    translated(el, seen);
  });

  it('asks for the missing field and sends nothing', async () => {
    const api = { providerConfigs: vi.fn().mockResolvedValue([]), setProviderConfig: vi.fn() };
    const { f, el } = setup(ProviderConfigsComponent, api);
    await settle(f);
    type(el, '#payment-key_id', 'rzp_id');
    submit(q(kind(el, 'payment'), 'form'));
    await settle(f);
    expect(api.setProviderConfig).not.toHaveBeenCalled();
    expect(kind(el, 'payment').textContent).toContain('⟦error.requiredFields⟧');
  });

  it('drops what was typed when another provider is chosen', async () => {
    const api = { providerConfigs: vi.fn().mockResolvedValue([]), setProviderConfig: vi.fn() };
    const { f, el } = setup(ProviderConfigsComponent, api);
    await settle(f);
    type(el, '#whatsapp-app_secret', 'abc');
    choose(el, '#whatsapp-provider', 'whatsapp_gateway');
    await settle(f);
    expect(el.querySelector('#whatsapp-app_secret')).toBeNull();
    choose(el, '#whatsapp-provider', 'whatsapp_cloud');
    await settle(f);
    expect(q<HTMLInputElement>(el, '#whatsapp-app_secret').value).toBe('');
  });

  it('shows a refusal next to its kind', async () => {
    const api = {
      providerConfigs: vi.fn().mockResolvedValue([]),
      setProviderConfig: vi.fn().mockRejectedValue(new ApiError(400, 'bad_request')),
    };
    const { f, el } = setup(ProviderConfigsComponent, api);
    await settle(f);
    type(el, '#erp-base_url', 'http://x');
    type(el, '#erp-api_key', 'k');
    submit(q(kind(el, 'erp'), 'form'));
    await settle(f);
    expect(kind(el, 'erp').textContent).toContain('⟦error.invalidCredentialFields⟧');
    expect(el.querySelectorAll('.cs-error')).toHaveLength(1);
  });

  it('removes only after a second click', async () => {
    const api = {
      providerConfigs: vi.fn().mockResolvedValue([razorpay]),
      revokeProviderConfig: vi.fn().mockResolvedValue({ ...razorpay, status: 'revoked', hint: undefined }),
    };
    const { f, el, seen } = setup(ProviderConfigsComponent, api);
    await settle(f);
    q(kind(el, 'payment'), '.revoke').click();
    await settle(f);
    expect(api.revokeProviderConfig).not.toHaveBeenCalled();
    q(kind(el, 'payment'), '.revoke-yes').click();
    await settle(f);
    expect(api.revokeProviderConfig).toHaveBeenCalledWith('payment');
    expect(kind(el, 'payment').textContent).toContain('⟦providers.revoked⟧');
    expect(kind(el, 'payment').querySelector('.revoke')).toBeNull();
    translated(el, seen);
  });

  it('tells a non owner why nothing is shown', async () => {
    const api = { providerConfigs: vi.fn().mockRejectedValue(new ApiError(403, 'forbidden')) };
    const { f, el } = setup(ProviderConfigsComponent, api);
    await settle(f);
    expect(el.textContent).toContain('⟦error.ownerOnly⟧');
    expect(el.querySelector('form')).toBeNull();
  });
});

const key: ApiKey = {
  uuid: 'k1', name: 'ERP sync', prefix: 'abcd1234', scopes: ['webhooks:read'], status: 'active',
  created_at: '2026-12-01T10:00:00Z',
};

describe('ApiKeysComponent', () => {
  const list = { items: [key], scopes: ['webhooks:read', 'webhooks:write'] };

  it('shows a new key once, and drops it when the owner has saved it', async () => {
    const api = {
      apiKeys: vi.fn().mockResolvedValue(list),
      createApiKey: vi.fn().mockResolvedValue({ ...key, uuid: 'k2', name: 'Till', key: 'dgk_new_FULLSECRET' }),
    };
    const { f, el, seen } = setup(ApiKeysComponent, api);
    await settle(f);
    submit(q(el, 'form'));
    await settle(f);
    expect(api.createApiKey).not.toHaveBeenCalled();
    expect(el.textContent).toContain('⟦error.apiKeyIncomplete⟧');

    type(el, '#key-name', ' Till ');
    q<HTMLInputElement>(el, 'input[value="webhooks:write"]').click();
    submit(q(el, 'form'));
    await settle(f);
    expect(api.createApiKey).toHaveBeenCalledWith('Till', ['webhooks:write']);
    expect(q(el, 'app-shown-once code').textContent).toBe('dgk_new_FULLSECRET');
    expect(el.querySelectorAll('[data-key]')).toHaveLength(2);
    expect(q<HTMLButtonElement>(el, 'form button').disabled).toBe(true);
    submit(q(el, 'form'));
    await settle(f);
    expect(api.createApiKey).toHaveBeenCalledTimes(1);
    translated(el, seen);

    q(el, '.stored').click();
    await settle(f);
    expect(el.innerHTML).not.toContain('FULLSECRET');
    expect(sessionStorage.getItem('dg.staff.session')).not.toContain('FULLSECRET');
  });

  it('revokes only after a second click', async () => {
    const api = {
      apiKeys: vi.fn().mockResolvedValue(list),
      revokeApiKey: vi.fn().mockResolvedValue({ ...key, status: 'revoked' }),
    };
    const { f, el } = setup(ApiKeysComponent, api);
    await settle(f);
    q(el, '.revoke').click();
    await settle(f);
    expect(api.revokeApiKey).not.toHaveBeenCalled();
    q(el, '.revoke-yes').click();
    await settle(f);
    expect(api.revokeApiKey).toHaveBeenCalledWith('k1');
    expect(el.textContent).toContain('⟦apikeys.status.revoked⟧');
    expect(el.querySelector('.revoke')).toBeNull();
  });

  it('goes to the staff sign in when the session has ended', async () => {
    const api = { apiKeys: vi.fn().mockRejectedValue(new ApiError(401, 'unauthorized')) };
    const { f, nav } = setup(ApiKeysComponent, api);
    await settle(f);
    expect(nav).toHaveBeenCalledWith(['/admin/login'], { queryParams: { return: '/admin/api-keys' } });
  });
});

const hook: WebhookEndpoint = {
  uuid: 'w1', url: 'https://erp.example/hook', description: 'ERP', event_types: ['event.failed'], status: 'active',
  secret_hint: '****beef', secret_version: 1, rotated_at: '2026-12-01T10:00:00Z', created_at: '2026-12-01T10:00:00Z',
};
const delivery: WebhookDelivery = {
  uuid: 'd1', endpoint_uuid: 'w1', event_type: 'event.failed', status: 'failed', attempts: 3, resends: 0,
  last_status_code: 500, last_error: 'http_status', created_at: '2026-12-01T10:00:00Z',
};
const eventTypes = [
  { type: 'event.failed', subscribable: true }, { type: 'fraud.flag.raised', subscribable: true },
  { type: 'webhook.test', subscribable: false },
];
const hooks = <T extends object>(more: T = {} as T) => ({
  webhooks: vi.fn().mockResolvedValue({ items: [hook], event_types: eventTypes }),
  deliveries: vi.fn().mockResolvedValue([delivery]),
  ...more,
});

describe('WebhooksComponent', () => {
  it('offers the sale, SIP, withdrawal and KYC events with a name each', async () => {
    const added = [
      'purchase.completed', 'purchase.refunded', 'counter_credit.completed', 'sip.executed', 'sip.failed',
      'withdrawal.completed', 'kyc.verified',
    ];
    const createWebhook = vi.fn().mockResolvedValue({ ...hook, secret: 'whsec_NEW' });
    const api = hooks({
      webhooks: vi.fn().mockResolvedValue({ items: [], event_types: added.map((type) => ({ type, subscribable: true })) }),
      createWebhook,
    });
    const { f, el, seen } = setup(WebhooksComponent, api);
    await settle(f);
    for (const type of added) {
      expect((EN as Record<string, string>)[`webhooks.event.${type}`], type).toBeTruthy();
      q<HTMLInputElement>(el, `input[value="${type}"]`).click();
    }
    type(el, '#hook-url', 'https://shop.example/in');
    submit(q(el, 'form'));
    await settle(f);
    expect(createWebhook).toHaveBeenCalledWith({ url: 'https://shop.example/in', description: '', event_types: added });
    translated(el, seen);
  });

  it('adds an address and shows its secret once', async () => {
    const api = hooks({ createWebhook: vi.fn().mockResolvedValue({ ...hook, secret: 'whsec_NEW' }) });
    const { f, el, seen } = setup(WebhooksComponent, api);
    await settle(f);
    expect(el.querySelector('input[value="webhook.test"]')).toBeNull();
    type(el, '#hook-url', 'http://plain.example');
    submit(q(el, 'form'));
    await settle(f);
    expect(api.createWebhook).not.toHaveBeenCalled();
    expect(el.textContent).toContain('⟦error.invalidWebhook⟧');

    type(el, '#hook-url', ' https://shop.example/in ');
    q<HTMLInputElement>(el, 'input[value="fraud.flag.raised"]').click();
    submit(q(el, 'form'));
    await settle(f);
    expect(api.createWebhook).toHaveBeenCalledWith(
      { url: 'https://shop.example/in', description: '', event_types: ['fraud.flag.raised'] });
    expect(q(el, 'app-shown-once code').textContent).toBe('whsec_NEW');
    expect(q<HTMLInputElement>(el, '#hook-url').value).toBe('');
    submit(q(el, 'form'));
    await settle(f);
    expect(api.createWebhook).toHaveBeenCalledTimes(1);
    translated(el, seen);
    q(el, '.stored').click();
    await settle(f);
    expect(el.innerHTML).not.toContain('whsec_NEW');
  });

  it('changes an address, turns it off and sends a test', async () => {
    const api = hooks({
      updateWebhook: vi.fn().mockResolvedValue(hook),
      testWebhook: vi.fn().mockResolvedValue({ delivery_uuid: 'd2' }),
    });
    const { f, el } = setup(WebhooksComponent, api);
    await settle(f);
    q(el, '.change').click();
    await settle(f);
    expect(q<HTMLInputElement>(el, '#hook-url').value).toBe(hook.url);
    type(el, '#hook-description', 'Books');
    submit(q(el, 'form'));
    await settle(f);
    expect(api.updateWebhook).toHaveBeenLastCalledWith('w1',
      { url: hook.url, description: 'Books', event_types: ['event.failed'] });
    q(el, '.toggle').click();
    await settle(f);
    expect(api.updateWebhook).toHaveBeenLastCalledWith('w1', { status: 'disabled' });
    const before = api.deliveries.mock.calls.length;
    q(el, '.test').click();
    await settle(f);
    expect(api.testWebhook).toHaveBeenCalledWith('w1');
    expect(api.deliveries.mock.calls.length).toBe(before + 1);
    expect(el.textContent).toContain('⟦webhooks.testQueued⟧');
  });

  it('rotates and removes only after a second click', async () => {
    const api = hooks({
      rotateWebhookSecret: vi.fn().mockResolvedValue({ ...hook, secret: 'whsec_ROTATED' }),
      deleteWebhook: vi.fn().mockResolvedValue(undefined),
    });
    const { f, el, seen } = setup(WebhooksComponent, api);
    await settle(f);
    q(el, '.rotate').click();
    await settle(f);
    expect(api.rotateWebhookSecret).not.toHaveBeenCalled();
    translated(el, seen);
    q(el, '.confirm-yes').click();
    await settle(f);
    expect(api.rotateWebhookSecret).toHaveBeenCalledWith('w1');
    expect(q(el, 'app-shown-once code').textContent).toBe('whsec_ROTATED');
    q(el, '.remove').click();
    await settle(f);
    expect(api.deleteWebhook).not.toHaveBeenCalled();
    q(el, '.confirm-yes').click();
    await settle(f);
    expect(api.deleteWebhook).toHaveBeenCalledWith('w1');
  });

  it('lists deliveries, filters them, shows the tries and sends one again', async () => {
    const api = hooks({
      delivery: vi.fn().mockResolvedValue({
        ...delivery,
        attempt_log: [{ attempt: 1, started_at: delivery.created_at, duration_ms: 12, status_code: 500, error: 'http_status' }],
      }),
      resendDelivery: vi.fn().mockResolvedValue(undefined),
    });
    const { f, el, seen } = setup(WebhooksComponent, api);
    await settle(f);
    choose(el, '#dl-status', 'failed');
    await settle(f);
    choose(el, '#dl-endpoint', 'w1');
    await settle(f);
    expect(api.deliveries).toHaveBeenLastCalledWith('w1', 'failed');
    q(el, '.details').click();
    await settle(f);
    expect(q(el, '[data-delivery=d1] ol').textContent).toContain('⟦deliveries.error.http_status⟧');
    translated(el, seen);
    q(el, '.resend').click();
    await settle(f);
    expect(api.resendDelivery).toHaveBeenCalledWith('d1');
  });

  it('keeps the answer of the filter chosen last', async () => {
    let release!: (items: WebhookDelivery[]) => void;
    const api = hooks();
    const { f, el } = setup(WebhooksComponent, api);
    await settle(f);
    api.deliveries.mockReturnValueOnce(new Promise((r) => (release = r))).mockResolvedValue([]);
    choose(el, '#dl-status', 'failed');
    choose(el, '#dl-status', 'pending');
    await settle(f);
    release([delivery]);
    await settle(f);
    expect(el.querySelector('[data-delivery]')).toBeNull();
  });

  it('says when a delivery cannot be sent again', async () => {
    const api = hooks({ resendDelivery: vi.fn().mockRejectedValue(new ApiError(409, 'not_resendable')) });
    const { f, el } = setup(WebhooksComponent, api);
    await settle(f);
    await settle(f);
    q(el, '.resend').click();
    await settle(f);
    await settle(f);
    expect(el.textContent).toContain('⟦error.notResendable⟧');
  });
});

const never = () => new Promise<never>(() => undefined);

describe('late answers and second clicks', () => {
  const second: WebhookDelivery = { ...delivery, uuid: 'd2' };
  const detail = (d: WebhookDelivery) => ({ ...d, attempt_log: [] });

  it('a slow refetch after sending again does not replace a filter chosen since', async () => {
    let release!: (items: WebhookDelivery[]) => void;
    const api = hooks({ resendDelivery: vi.fn().mockResolvedValue(undefined) });
    const { f, el } = setup(WebhooksComponent, api);
    await settle(f);
    await settle(f);
    api.deliveries.mockReturnValueOnce(new Promise((r) => (release = r))).mockResolvedValue([]);
    q(el, '.resend').click();
    await settle(f);
    choose(el, '#dl-status', 'pending');
    await settle(f);
    release([delivery]);
    await settle(f);
    expect(el.querySelector('[data-delivery]')).toBeNull();
  });

  it('the tries asked for last are the ones shown, and closing them stays closed', async () => {
    const releases: (() => void)[] = [];
    const api = hooks({
      delivery: vi.fn((uuid: string) =>
        new Promise((r) => releases.push(() => r(detail(uuid === 'd1' ? delivery : second))))),
    });
    api.deliveries.mockResolvedValue([delivery, second]);
    const { f, el } = setup(WebhooksComponent, api);
    await settle(f);
    await settle(f);
    const tries = (d: string) => q(el, `[data-delivery=${d}] .details`);
    tries('d1').click();
    tries('d2').click();
    releases[1]();
    await settle(f);
    releases[0]();
    await settle(f);
    expect(el.querySelector('[data-delivery=d2] ol')).not.toBeNull();
    expect(el.querySelector('[data-delivery=d1] ol')).toBeNull();

    tries('d1').click();
    tries('d2').click(); // closes what is open
    releases[2]();
    await settle(f);
    expect(el.querySelector('ol')).toBeNull();
  });

  it('a second change while one is on its way does nothing', async () => {
    const api = {
      providerConfigs: vi.fn().mockResolvedValue([razorpay]),
      setProviderConfig: vi.fn(never),
      revokeProviderConfig: vi.fn(never),
    };
    const { f } = setup(ProviderConfigsComponent, api);
    await settle(f);
    const c = f.componentInstance;
    c.type('payment', 'key_id', 'i');
    c.type('payment', 'key_secret', 's');
    void c.save('payment');
    c.problem.set({ kind: 'erp', key: 'error.requiredFields' });
    void c.save('payment');
    void c.revoke('payment');
    expect(api.setProviderConfig).toHaveBeenCalledTimes(1);
    expect(api.revokeProviderConfig).not.toHaveBeenCalled();
    // The ignored clicks leave the messages on screen as they were.
    expect(c.problem()).toEqual({ kind: 'erp', key: 'error.requiredFields' });
  });

  it('sends one request for a double click on keys and addresses', async () => {
    const keys = {
      apiKeys: vi.fn().mockResolvedValue({ items: [key], scopes: ['webhooks:read'] }),
      createApiKey: vi.fn(never),
    };
    const k = setup(ApiKeysComponent, keys);
    await settle(k.f);
    k.f.componentInstance.name.set('n');
    k.f.componentInstance.toggle('webhooks:read');
    void k.f.componentInstance.create();
    void k.f.componentInstance.create();
    expect(keys.createApiKey).toHaveBeenCalledTimes(1);

    TestBed.resetTestingModule();
    const api = hooks({ createWebhook: vi.fn(never) });
    const w = setup(WebhooksComponent, api);
    await settle(w.f);
    w.f.componentInstance.edit({ url: 'HTTPS://shop.example/in' });
    void w.f.componentInstance.save();
    void w.f.componentInstance.save();
    expect(api.createWebhook).toHaveBeenCalledTimes(1);
  });

  it('tells a non owner why keys and addresses are not shown', async () => {
    const refused = () => vi.fn().mockRejectedValue(new ApiError(403, 'forbidden'));
    const screens: [Type<unknown>, object][] = [
      [ApiKeysComponent, { apiKeys: refused() }],
      [WebhooksComponent, { webhooks: refused(), deliveries: refused() }],
    ];
    for (const [component, api] of screens) {
      TestBed.resetTestingModule();
      const { f, el } = setup(component, api);
      await settle(f);
      expect(el.textContent).toContain('⟦error.ownerOnly⟧');
      expect(el.querySelector('form')).toBeNull();
    }
  });
});
