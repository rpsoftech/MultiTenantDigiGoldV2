import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { ApiError } from '../api/api-error';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';
import { StaffTokens } from './staff-types';

const tokens = (n: string): StaffTokens => ({
  access_token: `a-${n}`, refresh_token: `r-${n}`, subject: { type: 'staff', uuid: 's1', role: 'owner' },
});

function setup() {
  sessionStorage.clear();
  TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
  return { api: TestBed.inject(StaffApi), http: TestBed.inject(HttpTestingController), auth: TestBed.inject(StaffAuthService) };
}
const tick = async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); };

describe('StaffApi', () => {
  it('a password alone does not sign in when a second step is needed', async () => {
    const { api, http, auth } = setup();
    const p = api.login('o@a.test', 'pw');
    http.expectOne('/v1/auth/staff/login').flush({ mfa: { status: 'required', token: 'dgm_1' }, subject: tokens('x').subject });
    await p;
    expect(auth.signedIn()).toBe(false);
  });

  it('keeps the tokens of a first sign in but never the recovery codes', async () => {
    const { api, http, auth } = setup();
    const p = api.confirmSecondStep('dgm_1', '123456');
    http.expectOne('/v1/auth/staff/login/totp/confirm').flush({ ...tokens('1'), recovery_codes: ['CODE-ONE'] });
    expect(await p).toEqual(['CODE-ONE']);
    expect(auth.signedIn()).toBe(true);
    expect(JSON.stringify(sessionStorage)).not.toContain('CODE-ONE');
  });

  it('saves with the version it was made from and the staff token', async () => {
    const { api, http, auth } = setup();
    auth.set(tokens('1'));
    const p = api.savePricing('gold', null, {
      mode: 'dynamic', fixed_rate_paise_g: 0, margin_type: 'none', margin_value: 0,
      gst_enabled: true, gst_bps: 300, weekend_trading: false,
    });
    const req = http.expectOne('/v1/admin/pricing/gold');
    expect(req.request.method).toBe('PUT');
    expect(req.request.headers.get('Authorization')).toBe('Bearer a-1');
    expect(req.request.body.base_updated_at).toBeNull();
    req.flush({ metal: 'gold', updated_at: 't1' });
    expect((await p).updated_at).toBe('t1');
  });

  it('refreshes once on 401, and signs out when the refresh fails', async () => {
    const { api, http, auth } = setup();
    auth.set(tokens('1'));
    const ok = api.pricing();
    http.expectOne('/v1/admin/pricing').flush({}, { status: 401, statusText: 'x' });
    await tick();
    http.expectOne('/v1/auth/refresh').flush(tokens('2'));
    await tick();
    const retry = http.expectOne('/v1/admin/pricing');
    expect(retry.request.headers.get('Authorization')).toBe('Bearer a-2');
    retry.flush({ items: [] });
    expect(await ok).toEqual([]);

    const failed = api.pricing().catch((e) => e);
    http.expectOne('/v1/admin/pricing').flush({}, { status: 401, statusText: 'x' });
    await tick();
    http.expectOne('/v1/auth/refresh').flush({}, { status: 401, statusText: 'x' });
    expect((await failed) as ApiError).toBeInstanceOf(ApiError);
    expect(auth.signedIn()).toBe(false);
  });
});
