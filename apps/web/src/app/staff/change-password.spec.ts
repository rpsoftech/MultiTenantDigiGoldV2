import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiError } from '../api/api-error';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { ChangePasswordComponent } from './change-password.component';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

const session = () =>
  TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });

function setup(changePassword = vi.fn().mockResolvedValue(null), signedIn = true) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: StaffApi, useValue: { changePassword } }, markedTranslation(seen)],
  });
  if (signedIn) session();
  const nav = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const f = TestBed.createComponent(ChangePasswordComponent);
  return { f, el: f.nativeElement as HTMLElement, seen, nav, changePassword };
}

const input = (el: Element, id: string) => el.querySelector<HTMLInputElement>(`#${id}`)!;
function fill(el: Element, current: string, next: string, again = next): void {
  for (const [id, value] of [['pw-current', current], ['pw-new', next], ['pw-again', again]]) {
    input(el, id).value = value;
    input(el, id).dispatchEvent(new Event('input'));
  }
  el.querySelector('form')!.dispatchEvent(new Event('submit'));
}
const alert = (el: Element) => el.querySelector('[role="alert"]')?.textContent?.trim();

describe('change password screen', () => {
  it('has a browser rendered route', () => {
    expect(routes.some((r) => r.path === 'admin/password')).toBe(true);
    const at = serverRoutes.findIndex((r) => r.path === 'admin/password');
    expect(at).toBeGreaterThanOrEqual(0);
    expect(at).toBeLessThan(serverRoutes.findIndex((r) => r.path === '**'));
  });

  it('sends a signed out visitor to the staff sign in', async () => {
    const { f, nav } = setup(vi.fn(), false);
    await settle(f);
    expect(nav).toHaveBeenCalledWith(['/admin/login'], { queryParams: { return: '/admin/password' } });
  });

  it('sends the change once, empties the fields and says so, all translated', async () => {
    const { f, el, seen, changePassword } = setup();
    await settle(f);
    fill(el, 'the old passphrase', 'a new passphrase');
    el.querySelector('form')!.dispatchEvent(new Event('submit'));
    await settle(f);
    expect(changePassword.mock.calls).toEqual([['the old passphrase', 'a new passphrase']]);
    for (const id of ['pw-current', 'pw-new', 'pw-again']) expect(input(el, id).value).toBe('');
    expect(el.querySelector('[role="status"]')?.textContent).toContain('password.saved');
    expectAllTranslated(el, seen);
  });

  it('asks the server nothing for a form that cannot succeed', async () => {
    const { f, el, changePassword } = setup();
    await settle(f);
    for (const [current, next, again, key] of [
      ['', 'a new passphrase', 'a new passphrase', 'error.requiredFields'],
      ['old passphrase', 'short', 'short', 'error.weakPassword'],
      ['old passphrase', 'a new passphrase', 'a new passphrasf', 'error.passwordMismatch'],
    ]) {
      fill(el, current, next, again);
      await settle(f);
      expect(alert(el)).toContain(key);
    }
    expect(changePassword).not.toHaveBeenCalled();
  });

  it('names what the server refused and keeps what was typed', async () => {
    const changePassword = vi.fn();
    const { f, el, seen } = setup(changePassword);
    await settle(f);
    for (const [code, key] of [
      ['wrong_password', 'error.wrongPassword'], ['weak_password', 'error.weakPassword'],
      ['same_password', 'error.samePassword'], ['rate_limited', 'error.rateLimited'],
    ]) {
      changePassword.mockRejectedValueOnce(new ApiError(code === 'rate_limited' ? 429 : 400, code));
      fill(el, 'old passphrase', 'a new passphrase');
      await settle(f);
      expect(alert(el), code).toContain(key);
      expect(input(el, 'pw-current').value).toBe('old passphrase');
      expect(el.querySelector('[role="status"]')).toBeNull();
    }
    expectAllTranslated(el, seen);
  });
});

describe('StaffApi.changePassword', () => {
  it('posts to the route of the contract with the staff token', async () => {
    sessionStorage.clear();
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    session();
    const done = TestBed.inject(StaffApi).changePassword('old', 'new');
    const req = TestBed.inject(HttpTestingController).expectOne('/v1/auth/staff/password');
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({ current_password: 'old', new_password: 'new' });
    expect(req.request.headers.get('Authorization')).toBe('Bearer a');
    req.flush(null, { status: 204, statusText: 'No Content' });
    await done;
  });
});
