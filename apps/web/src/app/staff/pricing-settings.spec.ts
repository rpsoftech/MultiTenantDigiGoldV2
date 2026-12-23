import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { ApiError } from '../api/api-error';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { formFrom, fromHundredths, toHundredths, valuesFrom } from './pricing-form';
import { PricingSettingsComponent } from './pricing-settings.component';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';
import { PricingSettings } from './staff-types';

const gold: PricingSettings = {
  metal: 'gold', mode: 'dynamic', fixed_rate_paise_g: 0, margin_type: 'percent', margin_value: 250,
  gst_enabled: true, gst_bps: 300, weekend_trading: true, updated_at: 't1',
};

function setup(api: object, signedIn = true) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({ providers: [provideRouter([]), { provide: StaffApi, useValue: api }, markedTranslation(seen)] });
  if (signedIn) {
    TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
  }
  const nav = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const f = TestBed.createComponent(PricingSettingsComponent);
  return { f, el: f.nativeElement as HTMLElement, seen, nav };
}
const section = (el: HTMLElement, metal: string) => el.querySelector<HTMLElement>(`[data-metal=${metal}]`)!;
const type = (el: HTMLElement, sel: string, v: string) => {
  const i = el.querySelector<HTMLInputElement>(sel)!;
  i.value = v;
  i.dispatchEvent(new Event('input'));
};
const submit = (el: HTMLElement, metal: string) => section(el, metal).querySelector('form')!.dispatchEvent(new Event('submit'));

describe('pricing form values', () => {
  it('converts rupees and percent without floating point', () => {
    expect(toHundredths('2.5')).toBe(250);
    expect(toHundredths('0')).toBe(0);
    for (const bad of ['', '-1', '1.234', '1e3', 'ten']) expect(toHundredths(bad)).toBeNull();
    expect(fromHundredths(250)).toBe('2.5');
    expect(fromHundredths(600000)).toBe('6000');
    expect(fromHundredths(5)).toBe('0.05');
    expect(fromHundredths(0)).toBe('0');
  });

  it('round trips stored settings', () => {
    const { metal: _m, updated_at: _u, ...values } = gold;
    expect(valuesFrom(formFrom(gold))).toEqual(values);
  });

  it('sends nothing that does not apply to a fixed price', () => {
    const v = valuesFrom({ ...formFrom(gold), mode: 'fixed', fixedRate: '6500.50', gst: false });
    expect(v).toEqual({
      mode: 'fixed', fixed_rate_paise_g: 650050, margin_type: 'none', margin_value: 0,
      gst_enabled: false, gst_bps: 300, weekend_trading: false,
    });
  });

  it('names what is wrong', () => {
    expect(valuesFrom({ ...formFrom(undefined), mode: 'fixed' })).toBe('error.invalidRate');
    expect(valuesFrom({ ...formFrom(gold), margin: 'x' })).toBe('error.invalidNumber');
  });
});

describe('PricingSettingsComponent', () => {
  it('shows stored values, says which metal is not set up, and saves from the stored version', async () => {
    const api = { pricing: vi.fn().mockResolvedValue([gold]), savePricing: vi.fn().mockResolvedValue({ ...gold, updated_at: 't2' }) };
    const { f, el, seen } = setup(api);
    await settle(f);
    expect(el.querySelector<HTMLInputElement>('#gold-margin')!.value).toBe('2.5');
    expect(section(el, 'gold').querySelector('.unset')).toBeNull();
    expect(section(el, 'silver').querySelector('.unset')).not.toBeNull();
    type(el, '#gold-margin', '3');
    submit(el, 'gold');
    await settle(f);
    expect(api.savePricing).toHaveBeenCalledWith('gold', 't1', expect.objectContaining({ margin_value: 300 }));
    expect(section(el, 'gold').textContent).toContain('⟦pricing.saved⟧');
    submit(el, 'gold');
    await settle(f);
    expect(api.savePricing).toHaveBeenLastCalledWith('gold', 't2', expect.anything());
    submit(el, 'silver');
    await settle(f);
    expect(api.savePricing).toHaveBeenLastCalledWith('silver', null, expect.objectContaining({ gst_bps: 300 }));
    expectAllTranslated(el, seen);
  });

  it('does not send a value it cannot read', async () => {
    const api = { pricing: vi.fn().mockResolvedValue([gold]), savePricing: vi.fn() };
    const { f, el } = setup(api);
    await settle(f);
    type(el, '#gold-margin', '2.555');
    submit(el, 'gold');
    await settle(f);
    expect(api.savePricing).not.toHaveBeenCalled();
    expect(section(el, 'gold').textContent).toContain('⟦error.invalidNumber⟧');
  });

  it('on a conflict shows what is stored now', async () => {
    const api = {
      pricing: vi.fn().mockResolvedValueOnce([gold]).mockResolvedValue([{ ...gold, margin_value: 400, updated_at: 't9' }]),
      savePricing: vi.fn().mockRejectedValue(new ApiError(409, 'settings_changed')),
    };
    const { f, el } = setup(api);
    await settle(f);
    submit(el, 'gold');
    await settle(f);
    expect(el.querySelector<HTMLInputElement>('#gold-margin')!.value).toBe('4');
    expect(section(el, 'gold').textContent).toContain('⟦error.settingsChanged⟧');
  });

  it('goes to the staff sign in when the session ends while reading after a conflict', async () => {
    const api = {
      pricing: vi.fn().mockResolvedValueOnce([gold]).mockRejectedValue(new ApiError(401, 'unauthorized')),
      savePricing: vi.fn().mockRejectedValue(new ApiError(409, 'settings_changed')),
    };
    const { f, el, nav } = setup(api);
    await settle(f);
    submit(el, 'gold');
    await settle(f);
    expect(nav).toHaveBeenCalledWith(['/admin/login'], { queryParams: { return: '/admin/pricing' } });
  });

  it('tells a signed in non owner why nothing is shown', async () => {
    const { f, el } = setup({ pricing: vi.fn().mockRejectedValue(new ApiError(403, 'forbidden')) });
    await settle(f);
    expect(el.textContent).toContain('⟦error.ownerOnly⟧');
    expect(el.querySelector('form')).toBeNull();
  });

  it('sends a signed out visitor to the staff sign in', async () => {
    const api = { pricing: vi.fn() };
    const { f, nav } = setup(api, false);
    await settle(f);
    expect(nav).toHaveBeenCalledWith(['/admin/login'], { queryParams: { return: '/admin/pricing' } });
    expect(api.pricing).not.toHaveBeenCalled();
  });
});
