import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { ApiError } from '../api/api-error';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { StaffApi } from './staff-api';
import { StaffLoginComponent } from './staff-login.component';

const step = (status: string) => ({ mfa: { status, token: 'dgm_1' } });

function setup(api: object) {
  const seen = new Set<string>();
  TestBed.configureTestingModule({ providers: [provideRouter([]), { provide: StaffApi, useValue: api }, markedTranslation(seen)] });
  const f = TestBed.createComponent(StaffLoginComponent);
  const nav = vi.spyOn(TestBed.inject(Router), 'navigateByUrl').mockResolvedValue(true);
  return { f, el: f.nativeElement as HTMLElement, seen, nav };
}

const type = (el: HTMLElement, sel: string, v: string) => {
  const i = el.querySelector<HTMLInputElement>(sel)!;
  i.value = v;
  i.dispatchEvent(new Event('input'));
};
const submit = (el: HTMLElement) => el.querySelector('form')!.dispatchEvent(new Event('submit'));

async function password(f: Parameters<typeof settle>[0], el: HTMLElement) {
  await settle(f);
  type(el, '#st-email', ' owner@a.test ');
  type(el, '#st-password', 'secret words');
  submit(el);
  await settle(f);
}

/** Keys and codes are data, not words to translate. */
const words = (el: HTMLElement) => {
  const copy = el.cloneNode(true) as HTMLElement;
  copy.querySelectorAll('.secret').forEach((n) => n.remove());
  return copy;
};

describe('StaffLoginComponent', () => {
  it('asks for the code after the password, then opens the settings', async () => {
    const api = { login: vi.fn().mockResolvedValue(step('required')), verifyCode: vi.fn().mockResolvedValue(undefined) };
    const { f, el, seen, nav } = setup(api);
    await password(f, el);
    expect(api.login).toHaveBeenCalledWith('owner@a.test', 'secret words');
    expect(nav).not.toHaveBeenCalled();
    type(el, '#st-code', '482913');
    submit(el);
    await settle(f);
    expect(api.verifyCode).toHaveBeenCalledWith('dgm_1', '482913', false);
    expect(nav).toHaveBeenCalledWith('/admin/pricing');
    expectAllTranslated(el, seen);
  });

  it('takes a recovery code instead', async () => {
    const api = { login: vi.fn().mockResolvedValue(step('required')), verifyCode: vi.fn().mockResolvedValue(undefined) };
    const { f, el } = setup(api);
    await password(f, el);
    el.querySelector<HTMLButtonElement>('.swap')!.click();
    await settle(f);
    type(el, '#st-code', 'AAAA-BBBB');
    submit(el);
    await settle(f);
    expect(api.verifyCode).toHaveBeenCalledWith('dgm_1', 'AAAA-BBBB', true);
  });

  it('first sign in: shows the key, then the recovery codes before going on', async () => {
    const api = {
      login: vi.fn().mockResolvedValue(step('enrollment_required')),
      setupSecondStep: vi.fn().mockResolvedValue({ secret: 'JBSWY3DP', otpauth_uri: 'otpauth://totp/x?secret=JBSWY3DP' }),
      confirmSecondStep: vi.fn().mockResolvedValue(['CODE-ONE', 'CODE-TWO']),
    };
    const { f, el, seen, nav } = setup(api);
    await password(f, el);
    expect(el.textContent).toContain('JBSWY3DP');
    expect(el.querySelector('a')!.getAttribute('href')).toBe('otpauth://totp/x?secret=JBSWY3DP');
    expectAllTranslated(words(el), seen);
    type(el, '#st-code', '111111');
    submit(el);
    await settle(f);
    expect(api.confirmSecondStep).toHaveBeenCalledWith('dgm_1', '111111');
    expect(el.textContent).toContain('CODE-ONE');
    expect(el.textContent).not.toContain('JBSWY3DP');
    expect(nav).not.toHaveBeenCalled();
    expectAllTranslated(words(el), seen);
    el.querySelector<HTMLButtonElement>('.done')!.click();
    await settle(f);
    expect(nav).toHaveBeenCalledWith('/admin/pricing');
  });

  it('a wrong code keeps the step; a spent token goes back to the password', async () => {
    const verifyCode = vi.fn()
      .mockRejectedValueOnce(new ApiError(401, 'invalid_code'))
      .mockRejectedValueOnce(new ApiError(401, 'unauthorized'));
    const { f, el, seen } = setup({ login: vi.fn().mockResolvedValue(step('required')), verifyCode });
    await password(f, el);
    type(el, '#st-code', '000000');
    submit(el);
    await settle(f);
    expect(el.textContent).toContain('⟦error.invalidCode⟧');
    submit(el);
    await settle(f);
    expect(el.textContent).toContain('⟦error.signInAgain⟧');
    expect(el.querySelector('#st-password')).not.toBeNull();
    expectAllTranslated(el, seen);
  });

  it('cannot leave the code step while the code is being checked', async () => {
    const api = { login: vi.fn().mockResolvedValue(step('required')), verifyCode: vi.fn(() => new Promise(() => {})) };
    const { f, el } = setup(api);
    await password(f, el);
    submit(el);
    await settle(f);
    expect(el.querySelector<HTMLButtonElement>('.swap')!.disabled).toBe(true);
  });

  it('cannot start again while the setup code is being confirmed', async () => {
    const api = {
      login: vi.fn().mockResolvedValue(step('enrollment_required')),
      setupSecondStep: vi.fn().mockResolvedValue({ secret: 'JBSWY3DP', otpauth_uri: 'otpauth://totp/x' }),
      confirmSecondStep: vi.fn(() => new Promise(() => {})),
    };
    const { f, el } = setup(api);
    await password(f, el);
    submit(el);
    await settle(f);
    expect(el.querySelector<HTMLButtonElement>('.again')!.disabled).toBe(true);
  });

  it('shows the lockout and the wrong password messages', async () => {
    const login = vi.fn()
      .mockRejectedValueOnce(new ApiError(401, 'invalid_credentials'))
      .mockRejectedValueOnce(new ApiError(429, 'rate_limited'));
    const { f, el } = setup({ login });
    await password(f, el);
    expect(el.textContent).toContain('⟦error.invalidCredentials⟧');
    submit(el);
    await settle(f);
    expect(el.textContent).toContain('⟦error.rateLimited⟧');
  });
});
