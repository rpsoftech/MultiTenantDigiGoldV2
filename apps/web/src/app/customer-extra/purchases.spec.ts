import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiClient } from '../api/api-client';
import { CustomerAuthService } from '../auth/customer-auth.service';
import { CustomerExtraApi } from './customer-extra-api';
import { PurchasesComponent } from './purchases.component';

const row = (uuid: string, state: string) => ({
  uuid, state, metal: 'gold', amount_paise: 600000, quantity_mg: 1000, created_at: '2026-12-01T10:00:00Z', payments: [],
});

describe('the customer payments screen', () => {
  it('lists purchases with their state and loads the older page', async () => {
    sessionStorage.clear();
    const seen = new Set<string>();
    const api = {
      purchases: vi.fn()
        .mockResolvedValueOnce({ items: [row('p1', 'refunded')], next_cursor: 'p1' })
        .mockResolvedValue({ items: [row('p2', 'awaiting_payment')] }),
    };
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: CustomerExtraApi, useValue: api }, { provide: ApiClient, useValue: {} },
        markedTranslation(seen)],
    });
    TestBed.inject(CustomerAuthService).set({
      token_type: 'Bearer', access_token: 'a', access_expires_at: '', refresh_token: 'r', refresh_expires_at: '',
      subject: { type: 'customer', uuid: 'c' },
    });
    const f = TestBed.createComponent(PurchasesComponent);
    let el = await settle(f);
    expect(el.querySelectorAll('[data-purchase]')).toHaveLength(1);
    expectAllTranslated(el, seen);
    el.querySelector<HTMLButtonElement>('button.more')!.click();
    el = await settle(f);
    expect(api.purchases).toHaveBeenLastCalledWith('p1');
    expect(el.querySelectorAll('[data-purchase]')).toHaveLength(2);
    expect(el.querySelector('button.more')).toBeNull();
  });
});
