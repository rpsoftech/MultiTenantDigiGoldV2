import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { CustomerAuthService } from '../auth/customer-auth.service';
import { ApiClient } from './api-client';
import { ApiError, errorKey } from './api-error';
import { Tokens } from './types';

const tokens = (n: string): Tokens => ({
  token_type: 'Bearer', access_token: `a-${n}`, access_expires_at: '2026-01-01T00:00:00Z',
  refresh_token: `r-${n}`, refresh_expires_at: '2026-02-01T00:00:00Z', subject: { type: 'customer', uuid: 'c1' },
});

function setup() {
  sessionStorage.clear();
  TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
  return { api: TestBed.inject(ApiClient), http: TestBed.inject(HttpTestingController), auth: TestBed.inject(CustomerAuthService) };
}

describe('ApiClient', () => {
  it('sends the bearer token and no tenant id: the domain names the tenant', async () => {
    const { api, http, auth } = setup();
    auth.set(tokens('1'));
    const p = api.createQuote({ metal: 'gold', amount_paise: 500000 });
    const req = http.expectOne('/v1/quotes');
    expect(req.request.headers.get('Authorization')).toBe('Bearer a-1');
    expect(req.request.headers.has('X-Tenant-ID')).toBe(false);
    expect(req.request.body).toEqual({ metal: 'gold', amount_paise: 500000 });
    req.flush({ uuid: 'q' }, { status: 201, statusText: 'Created' });
    expect((await p).uuid).toBe('q');
  });

  it('rates need no sign in', async () => {
    const { api, http } = setup();
    const p = api.rates();
    const req = http.expectOne('/v1/rates');
    expect(req.request.headers.has('Authorization')).toBe(false);
    req.flush({ rates: [{ metal: 'gold', available: false, reason: 'market_closed' }] });
    expect((await p)[0]!.reason).toBe('market_closed');
  });

  it('withdrawal carries the idempotency key', async () => {
    const { api, http, auth } = setup();
    auth.set(tokens('1'));
    const p = api.createWithdrawal({ metal: 'gold', quantity_mg: 4000, payout_type: 'cash' }, 'key-12345678');
    const req = http.expectOne('/v1/withdrawals');
    expect(req.request.headers.get('Idempotency-Key')).toBe('key-12345678');
    req.flush({ uuid: 'w' }, { status: 201, statusText: 'Created' });
    await p;
  });

  it('maps API errors to code and retry-after', async () => {
    const { api, http } = setup();
    const p = api.requestOtp('9876543210');
    http.expectOne('/v1/auth/customer/otp/request').flush(
      { error: { code: 'rate_limited', message: 'slow down' } },
      { status: 429, statusText: 'x', headers: { 'Retry-After': '42' } },
    );
    const e = (await p.catch((x) => x)) as ApiError;
    expect(e).toBeInstanceOf(ApiError);
    expect([e.status, e.code, e.retryAfterSeconds]).toEqual([429, 'rate_limited', 42]);
  });

  it('a 410 on a quote is an expired quote and keeps the lapsed quote', async () => {
    const { api, http, auth } = setup();
    auth.set(tokens('1'));
    const p = api.getQuote('q-1');
    http.expectOne('/v1/quotes/q-1').flush({ uuid: 'q-1', expired: true }, { status: 410, statusText: 'Gone' });
    const e = (await p.catch((x) => x)) as ApiError;
    expect(e.code).toBe('quote_expired');
    expect((e.body as any).uuid).toBe('q-1');
  });

  it('a dropped connection is a network error', async () => {
    const { api, http } = setup();
    const p = api.rates();
    http.expectOne('/v1/rates').error(new ProgressEvent('error'));
    expect(((await p.catch((x) => x)) as ApiError).code).toBe('network');
  });

  it('a 401 refreshes once and retries; a failed refresh signs out', async () => {
    const { api, http, auth } = setup();
    auth.set(tokens('1'));
    const p = api.listWithdrawals();
    http.expectOne('/v1/withdrawals').flush({}, { status: 401, statusText: 'x' });
    await Promise.resolve();
    await new Promise((r) => setTimeout(r));
    http.expectOne('/v1/auth/refresh').flush(tokens('2'));
    await new Promise((r) => setTimeout(r));
    const retry = http.expectOne('/v1/withdrawals');
    expect(retry.request.headers.get('Authorization')).toBe('Bearer a-2');
    retry.flush({ withdrawals: [] });
    expect(await p).toEqual([]);

    const q = api.listWithdrawals();
    await new Promise((r) => setTimeout(r));
    http.expectOne('/v1/withdrawals').flush({}, { status: 401, statusText: 'x' });
    await new Promise((r) => setTimeout(r));
    http.expectOne('/v1/auth/refresh').flush({}, { status: 401, statusText: 'x' });
    await expect(q).rejects.toMatchObject({ status: 401 });
    expect(auth.signedIn()).toBe(false);
  });

  it('verify stores the tokens for this tab only', async () => {
    const { api, http, auth } = setup();
    const p = api.verifyOtp('9876543210', '482913');
    http.expectOne('/v1/auth/customer/otp/verify').flush(tokens('1'));
    await p;
    expect(auth.signedIn()).toBe(true);
    expect(sessionStorage.getItem('dg.customer.session')).toContain('a-1');
    expect(localStorage.getItem('dg.customer.session')).toBeNull();
  });
});

describe('errorKey', () => {
  it('never returns server text and falls back to a generic key', () => {
    expect(errorKey(new ApiError(503, 'market_closed', 'secret detail'))).toBe('error.marketClosed');
    expect(errorKey(new ApiError(500, 'weird'))).toBe('error.generic');
    expect(errorKey(new Error('boom'))).toBe('error.generic');
  });
});

describe('ApiClient parallel refresh', () => {
  const tick = () => new Promise((r) => setTimeout(r));

  it('a refresh spent by the first caller is not spent twice, and the session survives', async () => {
    const { api, http, auth } = setup();
    auth.set(tokens('1'));
    const a = api.call('GET', '/v1/auth/me');
    const b = api.call('GET', '/v1/withdrawals');
    await tick();
    http.expectOne('/v1/auth/me').flush({}, { status: 401, statusText: 'x' });
    http.expectOne('/v1/withdrawals').flush({}, { status: 401, statusText: 'x' });
    await tick();
    const refreshes = http.match('/v1/auth/refresh');
    expect(refreshes.length).toBe(1);
    refreshes[0]!.flush(tokens('2'));
    await tick();
    http.expectOne('/v1/auth/me').flush({ ok: 1 });
    http.expectOne('/v1/withdrawals').flush({ withdrawals: [] });
    await expect(a).resolves.toEqual({ ok: 1 });
    await expect(b).resolves.toEqual({ withdrawals: [] });
    expect(auth.signedIn()).toBe(true);
  });
});
