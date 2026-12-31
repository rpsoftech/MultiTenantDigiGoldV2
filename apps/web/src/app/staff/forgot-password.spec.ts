import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Type } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { ActivatedRoute, provideRouter } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiError } from '../api/api-error';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { ForgotPasswordComponent } from './forgot-password.component';
import { ResetPasswordComponent } from './reset-password.component';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

function setup<T>(component: Type<T>, api: object, fragment: string | null = null) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [
      provideRouter([]), { provide: StaffApi, useValue: api }, markedTranslation(seen),
      { provide: ActivatedRoute, useValue: { snapshot: { fragment } } },
    ],
  });
  const f = TestBed.createComponent(component);
  return { f, el: f.nativeElement as HTMLElement, seen };
}

function type(el: Element, id: string, value: string): void {
  const i = el.querySelector<HTMLInputElement>(`#${id}`)!;
  i.value = value;
  i.dispatchEvent(new Event('input'));
}
const submit = (el: Element) => el.querySelector('form')!.dispatchEvent(new Event('submit'));
const alert = (el: Element) => el.querySelector('[role="alert"]')?.textContent?.trim();

describe('forgotten password screens', () => {
  it('have browser rendered routes', () => {
    for (const path of ['admin/forgot', 'admin/reset']) {
      expect(routes.some((r) => r.path === path)).toBe(true);
      const at = serverRoutes.findIndex((r) => r.path === path);
      expect(at).toBeGreaterThanOrEqual(0);
      expect(at).toBeLessThan(serverRoutes.findIndex((r) => r.path === '**'));
    }
  });

  it('asks for a link and says the same thing for any account', async () => {
    const requestPasswordReset = vi.fn().mockResolvedValue(null);
    const { f, el, seen } = setup(ForgotPasswordComponent, { requestPasswordReset });
    await settle(f);
    submit(el);
    await settle(f);
    expect(alert(el)).toContain('error.emailRequired');
    expect(requestPasswordReset).not.toHaveBeenCalled();
    type(el, 'fp-email', ' owner@shop.example ');
    submit(el);
    submit(el);
    await settle(f);
    expect(requestPasswordReset.mock.calls).toEqual([['owner@shop.example']]);
    expect(el.querySelector('[role="status"]')?.textContent).toContain('forgot.sent');
    expectAllTranslated(el, seen);
  });

  it('keeps the form and names a refused request', async () => {
    const requestPasswordReset = vi.fn().mockRejectedValue(new ApiError(429, 'rate_limited'));
    const { f, el } = setup(ForgotPasswordComponent, { requestPasswordReset });
    await settle(f);
    type(el, 'fp-email', 'owner@shop.example');
    submit(el);
    await settle(f);
    expect(alert(el)).toContain('error.rateLimited');
    expect(el.querySelector('[role="status"]')).toBeNull();
  });

  it('sets the password with the token of the link and drops any session', async () => {
    const resetPassword = vi.fn().mockResolvedValue(null);
    const { f, el, seen } = setup(ResetPasswordComponent, { resetPassword }, 'token=pr_abc');
    const auth = TestBed.inject(StaffAuthService);
    auth.set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
    await settle(f);
    for (const [next, again, key] of [
      ['', '', 'error.requiredFields'], ['short', 'short', 'error.weakPassword'],
      ['a new passphrase', 'a new passphrasf', 'error.passwordMismatch'],
    ]) {
      type(el, 'rp-new', next);
      type(el, 'rp-again', again);
      submit(el);
      await settle(f);
      expect(alert(el)).toContain(key);
    }
    expect(resetPassword).not.toHaveBeenCalled();
    type(el, 'rp-again', 'a new passphrase');
    submit(el);
    submit(el);
    await settle(f);
    expect(resetPassword.mock.calls).toEqual([['pr_abc', 'a new passphrase']]);
    expect(auth.signedIn()).toBe(false);
    expect(el.querySelector('form')).toBeNull();
    expectAllTranslated(el, seen);
  });

  it('says a used or missing link is no good', async () => {
    const resetPassword = vi.fn().mockRejectedValue(new ApiError(400, 'invalid_reset'));
    const used = setup(ResetPasswordComponent, { resetPassword }, 'token=pr_abc');
    await settle(used.f);
    type(used.el, 'rp-new', 'a new passphrase');
    type(used.el, 'rp-again', 'a new passphrase');
    submit(used.el);
    await settle(used.f);
    expect(alert(used.el)).toContain('error.invalidReset');
    expectAllTranslated(used.el, used.seen);

    TestBed.resetTestingModule();
    const none = setup(ResetPasswordComponent, { resetPassword }, null);
    await settle(none.f);
    expect(alert(none.el)).toContain('error.invalidReset');
    expect(none.el.querySelector('form')).toBeNull();
  });
});

describe('StaffApi password reset', () => {
  it('calls the routes of the contract without a token', async () => {
    sessionStorage.clear();
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
    const api = TestBed.inject(StaffApi);
    const http = TestBed.inject(HttpTestingController);
    for (const [call, url, body] of [
      [() => api.requestPasswordReset('e@x.example'), '/v1/auth/staff/password/forgot', { email: 'e@x.example' }],
      [() => api.resetPassword('pr_t', 'new'), '/v1/auth/staff/password/reset', { token: 'pr_t', new_password: 'new' }],
    ] as [() => Promise<void>, string, object][]) {
      const done = call();
      const req = http.expectOne(url);
      expect(req.request.method).toBe('POST');
      expect(req.request.body).toEqual(body);
      expect(req.request.headers.has('Authorization')).toBe(false);
      req.flush(null);
      await done;
    }
  });
});
