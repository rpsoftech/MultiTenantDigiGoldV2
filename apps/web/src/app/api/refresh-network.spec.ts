import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { CustomerAuthService } from '../auth/customer-auth.service';
import { StaffApi } from '../staff/staff-api';
import { StaffAuthService } from '../staff/staff-auth.service';
import { StaffTokens } from '../staff/staff-types';
import { ApiClient } from './api-client';
import { Tokens } from './types';

const tick = () => new Promise((r) => setTimeout(r));

const customer: Tokens = {
  token_type: 'Bearer', access_token: 'a-1', access_expires_at: '2026-01-01T00:00:00Z',
  refresh_token: 'r-1', refresh_expires_at: '2026-02-01T00:00:00Z', subject: { type: 'customer', uuid: 'c1' },
};
const staff: StaffTokens = { access_token: 'a-1', refresh_token: 'r-1', subject: { type: 'staff', uuid: 's1', role: 'owner' } };

function setup(who: 'customer' | 'staff') {
  sessionStorage.clear();
  TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
  const http = TestBed.inject(HttpTestingController);
  if (who === 'customer') {
    const auth = TestBed.inject(CustomerAuthService);
    auth.set(customer);
    return { http, auth, call: () => TestBed.inject(ApiClient).call('GET', '/v1/thing') };
  }
  const auth = TestBed.inject(StaffAuthService);
  auth.set(staff);
  return { http, auth, call: () => TestBed.inject(StaffApi).call('GET', '/v1/thing') };
}

for (const who of ['customer', 'staff'] as const) {
  describe(`token refresh that does not get an answer (${who})`, () => {
    for (const [name, status] of [['the network is down', 0], ['the server fails', 503]] as const) {
      it(`keeps the session when ${name}`, async () => {
        const { http, auth, call } = setup(who);
        const p = call().catch((e: unknown) => e);
        http.expectOne('/v1/thing').flush({}, { status: 401, statusText: 'x' });
        await tick();
        const refresh = http.expectOne('/v1/auth/refresh');
        if (status === 0) refresh.error(new ProgressEvent('error'));
        else refresh.flush({}, { status, statusText: 'x' });
        await p;
        expect(auth.signedIn()).toBe(true);
        expect(auth.refreshToken()).toBe('r-1');
      });
    }

    it('signs out when the server refuses the refresh token', async () => {
      const { http, auth, call } = setup(who);
      const p = call().catch((e: unknown) => e);
      http.expectOne('/v1/thing').flush({}, { status: 401, statusText: 'x' });
      await tick();
      http.expectOne('/v1/auth/refresh').flush({}, { status: 401, statusText: 'x' });
      await p;
      expect(auth.signedIn()).toBe(false);
    });
  });
}
