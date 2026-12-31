import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiError } from '../api/api-error';
import { FailedRefundsComponent } from './failed-refunds.component';
import { ShopApi } from './shop-api';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

const row = {
  uuid: 'p1', state: 'refund_failed', metal: 'gold', amount_paise: 600000, quantity_mg: 1000, created_at: '2026-12-01T10:00:00Z',
  payments: [{ uuid: 'x1', status: 'refund_failed', amount_paise: 599999, provider_payment_id: 'pay_9' }],
};

function setup(api: object) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: ShopApi, useValue: api }, { provide: StaffApi, useValue: {} }, markedTranslation(seen)],
  });
  TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
  vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  return { f: TestBed.createComponent(FailedRefundsComponent), seen };
}

describe('failed refunds', () => {
  it('lists what was not returned and asks the gateway again', async () => {
    const api = {
      failedRefunds: vi.fn().mockResolvedValueOnce({ items: [row] }).mockResolvedValue({ items: [] }),
      retryRefund: vi.fn().mockResolvedValue(row),
    };
    const { f, seen } = setup(api);
    let el = await settle(f);
    expect(el.textContent).toContain('pay_9');
    const words = el.cloneNode(true) as HTMLElement;
    words.querySelectorAll('[data-value]').forEach((x) => x.remove());
    expectAllTranslated(words, seen);
    el.querySelector<HTMLButtonElement>('button.retry')!.click();
    el = await settle(f);
    expect(api.retryRefund).toHaveBeenCalledWith('p1', expect.any(String));
    expect(el.querySelector('[data-purchase]')).toBeNull();
  });

  it('says that only the owner can retry', async () => {
    const api = {
      failedRefunds: vi.fn().mockResolvedValue({ items: [row] }),
      retryRefund: vi.fn().mockRejectedValue(new ApiError(403, 'forbidden')),
    };
    const { f } = setup(api);
    let el = await settle(f);
    el.querySelector<HTMLButtonElement>('button.retry')!.click();
    el = await settle(f);
    expect(el.textContent).toContain('error.ownerOnly');
  });
});
