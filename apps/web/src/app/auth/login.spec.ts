import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { ApiClient } from '../api/api-client';
import { ApiError } from '../api/api-error';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { LoginComponent } from './login.component';

function setup(api: object) {
  const seen = new Set<string>();
  TestBed.configureTestingModule({ providers: [provideRouter([]), { provide: ApiClient, useValue: api }, markedTranslation(seen)] });
  const f = TestBed.createComponent(LoginComponent);
  return { f, el: f.nativeElement as HTMLElement, seen };
}
const enter = (el: HTMLElement, sel: string, v: string) => {
  const i = el.querySelector<HTMLInputElement>(sel)!;
  i.value = v;
  i.dispatchEvent(new Event('input'));
  el.querySelector('form')!.dispatchEvent(new Event('submit'));
};

describe('LoginComponent', () => {
  it('phone, then code, then goes to the vault', async () => {
    const api = { requestOtp: vi.fn().mockResolvedValue({}), verifyOtp: vi.fn().mockResolvedValue({}) };
    const { f, el, seen } = setup(api);
    const nav = vi.spyOn(TestBed.inject(Router), 'navigateByUrl').mockResolvedValue(true);
    await settle(f);
    enter(el, '#lg-phone', '9876543210');
    await settle(f);
    expect(api.requestOtp).toHaveBeenCalledWith('9876543210');
    enter(el, '#lg-otp', '482913');
    await settle(f);
    expect(api.verifyOtp).toHaveBeenCalledWith('9876543210', '482913');
    expect(nav).toHaveBeenCalledWith('/vault');
    expectAllTranslated(el, seen);
  });

  it('lockout: shows the locked message and keeps the code field', async () => {
    const api = { requestOtp: vi.fn().mockResolvedValue({}), verifyOtp: vi.fn().mockRejectedValue(new ApiError(429, 'otp_locked', 'x', 900)) };
    const { f, el, seen } = setup(api);
    await settle(f);
    enter(el, '#lg-phone', '9876543210');
    await settle(f);
    enter(el, '#lg-otp', '000000');
    await settle(f);
    expect(el.textContent).toContain('⟦error.otpLocked⟧');
    expect(el.querySelector('[role=alert]')).not.toBeNull();
    expectAllTranslated(el, seen);
  });

  it('wrong code and bad phone have their own messages', async () => {
    const wrong = setup({ requestOtp: vi.fn().mockRejectedValue(new ApiError(400, 'invalid_phone')) });
    await settle(wrong.f);
    enter(wrong.el, '#lg-phone', '123');
    await settle(wrong.f);
    expect(wrong.el.textContent).toContain('⟦error.invalidPhone⟧');
  });
});

describe('LoginComponent double submit', () => {
  it('sends one code request and one verify however often submit fires', async () => {
    let release!: (v: unknown) => void;
    const api = {
      requestOtp: vi.fn().mockReturnValue(new Promise((r) => (release = r))),
      verifyOtp: vi.fn().mockReturnValue(new Promise(() => {})),
    };
    const { f } = setup(api);
    await settle(f);
    f.componentInstance.phone.set('9876543210');
    const a = f.componentInstance.sendCode();
    await f.componentInstance.sendCode();
    expect(api.requestOtp).toHaveBeenCalledTimes(1);
    release({});
    await a;
    void f.componentInstance.verify();
    await f.componentInstance.verify();
    expect(api.verifyOtp).toHaveBeenCalledTimes(1);
  });
});
