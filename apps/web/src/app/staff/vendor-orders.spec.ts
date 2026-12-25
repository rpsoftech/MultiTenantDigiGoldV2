import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiError } from '../api/api-error';
import { ShopApi } from './shop-api';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';
import { ageOf, VendorOrdersComponent } from './vendor-orders.component';

const failed = {
  uuid: 'o1', transaction_uuid: 'sale-1', metal: 'gold', quantity_mg: 1500, status: 'failed', attempts: 1,
  error_code: 'vendor_refused', created_at: '2026-12-01T10:00:00Z',
};
const waiting = { ...failed, uuid: 'o2', transaction_uuid: 'sale-2', status: 'pending', error_code: 'no_rate' };
const page = (...items: object[]) => ({ items, counts: { waiting: 1, failed: 1 } });

function setup(api: object) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: ShopApi, useValue: api }, { provide: StaffApi, useValue: {} }, markedTranslation(seen)],
  });
  TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
  vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  return { f: TestBed.createComponent(VendorOrdersComponent), seen };
}

const translated = (el: HTMLElement, seen: Set<string>) => {
  const words = el.cloneNode(true) as HTMLElement;
  words.querySelectorAll('[data-value]').forEach((x) => x.remove());
  expectAllTranslated(words, seen);
};

describe('vendor orders', () => {
  it('lists waiting and failed orders, and offers to send only a failed one again', async () => {
    const api = {
      vendorOrders: vi.fn().mockResolvedValueOnce(page(failed, waiting)).mockResolvedValue(page(waiting)),
      retryVendorOrder: vi.fn().mockResolvedValue(failed),
    };
    const { f, seen } = setup(api);
    let el = await settle(f);
    expect(el.textContent).toContain('sale-1');
    expect(el.textContent).toContain('1.500 g');
    expect(el.textContent).toContain('vendorOrders.problem.vendor_refused');
    expect(el.querySelectorAll('button.retry')).toHaveLength(1);
    expect(el.querySelector('[data-order=o2] button')).toBeNull();
    translated(el, seen);
    el.querySelector<HTMLButtonElement>('button.retry')!.click();
    el = await settle(f);
    expect(api.retryVendorOrder).toHaveBeenCalledWith('o1', expect.any(String));
    expect(el.querySelector('[data-order=o1]')).toBeNull();
    expect(el.textContent).toContain('vendorOrders.sent');
  });

  it.each([
    [new ApiError(403, 'forbidden'), 'error.ownerOnly'],
    [new ApiError(409, 'vendor_order_not_failed'), 'vendorOrders.notFailed'],
  ])('says why a retry was refused and reads the list again', async (refusal, message) => {
    const api = { vendorOrders: vi.fn().mockResolvedValue(page(failed)), retryVendorOrder: vi.fn().mockRejectedValue(refusal) };
    const { f } = setup(api);
    let el = await settle(f);
    el.querySelector<HTMLButtonElement>('button.retry')!.click();
    el = await settle(f);
    expect(el.textContent).toContain(message);
    expect(el.textContent).not.toContain('vendorOrders.sent');
    expect(api.vendorOrders).toHaveBeenCalledTimes(2);
  });

  it('counts the age in the largest whole unit', () => {
    const at = Date.parse('2026-12-01T10:00:00Z');
    expect(ageOf('2026-12-01T10:00:00Z', at + 59 * 60_000)).toEqual({ n: 59, unit: 'minutes' });
    expect(ageOf('2026-12-01T10:00:00Z', at + 3 * 3_600_000)).toEqual({ n: 3, unit: 'hours' });
    expect(ageOf('2026-12-01T10:00:00Z', at + 72 * 3_600_000)).toEqual({ n: 3, unit: 'days' });
  });
});
