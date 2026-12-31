import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiError } from '../api/api-error';
import { CustomerAuthService } from '../auth/customer-auth.service';
import { CustomerExtraApi } from './customer-extra-api';
import { ProfileComponent } from './profile.component';

const stored = { first_name: 'Asha', last_name: '', address: '12 Lake Road', email: '' };

function setup(api: object) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [provideRouter([]), markedTranslation(seen), { provide: CustomerExtraApi, useValue: api }],
  });
  TestBed.inject(CustomerAuthService).set({
    token_type: 'Bearer', access_token: 'a', access_expires_at: '', refresh_token: 'r', refresh_expires_at: '',
    subject: { type: 'customer', uuid: 'c' },
  });
  const f = TestBed.createComponent(ProfileComponent);
  return { f, el: f.nativeElement as HTMLElement, seen };
}

const type = (el: HTMLElement, name: string, value: string) => {
  const input = el.querySelector<HTMLInputElement>(`input[name="${name}"]`)!;
  input.value = value;
  input.dispatchEvent(new Event('input'));
};
const submit = (el: HTMLElement) => el.querySelector('form')!.dispatchEvent(new Event('submit'));

describe('profile', () => {
  it('shows what is stored and saves the whole profile', async () => {
    const api = { profile: vi.fn().mockResolvedValue(stored), saveProfile: vi.fn().mockImplementation(async (p) => p) };
    const { f, el, seen } = setup(api);
    await settle(f);
    expect(el.querySelector<HTMLInputElement>('input[name="address"]')!.value).toBe('12 Lake Road');
    type(el, 'last_name', 'Patil');
    submit(el);
    await settle(f);
    expect(api.saveProfile).toHaveBeenCalledWith({ ...stored, last_name: 'Patil' });
    expect(el.querySelector('[role="status"]')).not.toBeNull();
    expectAllTranslated(el, seen);
  });

  it('asks for a name before it sends anything', async () => {
    const api = { profile: vi.fn().mockResolvedValue(stored), saveProfile: vi.fn() };
    const { f, el } = setup(api);
    await settle(f);
    type(el, 'first_name', '  ');
    submit(el);
    await settle(f);
    expect(api.saveProfile).not.toHaveBeenCalled();
    expect(el.textContent).toContain('error.nameNeeded');
  });

  it('puts a verified name back and keeps the other changes', async () => {
    const api = { profile: vi.fn().mockResolvedValue(stored), saveProfile: vi.fn().mockRejectedValue(new ApiError(409, 'name_locked')) };
    const { f, el } = setup(api);
    await settle(f);
    type(el, 'first_name', 'Usha');
    type(el, 'address', '1 New Road');
    submit(el);
    await settle(f);
    await settle(f);
    expect(el.textContent).toContain('error.nameLocked');
    expect(el.querySelector<HTMLInputElement>('input[name="first_name"]')!.value).toBe('Asha');
    expect(el.querySelector<HTMLInputElement>('input[name="address"]')!.value).toBe('1 New Road');
  });

  it('still says the name is locked when the verified name cannot be read back', async () => {
    const api = {
      profile: vi.fn().mockResolvedValueOnce(stored).mockRejectedValue(new ApiError(0, 'network')),
      saveProfile: vi.fn().mockRejectedValue(new ApiError(409, 'name_locked')),
    };
    const { f, el } = setup(api);
    await settle(f);
    type(el, 'first_name', 'Usha');
    submit(el);
    await settle(f);
    await settle(f);
    expect(api.profile).toHaveBeenCalledTimes(2);
    expect(el.textContent).toContain('error.nameLocked');
    expect(el.querySelector('form')).not.toBeNull();
  });

  it('offers no form when the profile could not be read, so nothing is overwritten', async () => {
    const api = { profile: vi.fn().mockRejectedValue(new ApiError(0, 'network')), saveProfile: vi.fn() };
    const { f, el } = setup(api);
    await settle(f);
    expect(el.querySelector('form')).toBeNull();
  });
});
