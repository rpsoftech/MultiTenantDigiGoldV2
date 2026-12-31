import { Type } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { ActivatedRoute, convertToParamMap, provideRouter, Router } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiError } from '../api/api-error';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { CustomerComponent } from './customer.component';
import { CustomersApi } from './customers-api';
import { CustomerRow, ShopTransaction } from './customers-types';
import { CustomersComponent } from './customers.component';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';
import { StaffNavComponent } from './staff-nav.component';
import { Role } from './shop-types';
import { TransactionListComponent } from './transaction-list.component';

const at = '2026-12-01T10:00:00Z';

const row = (over: Partial<CustomerRow> = {}): CustomerRow => ({
  uuid: 'c1', name: 'Asha Shah', phone_masked: '******3210', kyc_tier: 'full', joined_at: at, ...over,
});
const movement = (over: Partial<ShopTransaction> = {}): ShopTransaction => ({
  uuid: 't1', type: 'buy_counter', metal: 'gold', quantity_mg: 1000, amount_paise: 600000, reversed: false, created_at: at,
  customer: { uuid: 'c1', name: 'Asha Shah', phone_masked: '******3210' }, ...over,
});

const fakeApi = () => ({
  customers: vi.fn().mockResolvedValue({ items: [row()] }),
  customer: vi.fn().mockResolvedValue(row()),
  phone: vi.fn().mockResolvedValue('9876543210'),
  balances: vi.fn().mockResolvedValue({ gold_mg: 1250, silver_mg: 0 }),
  plans: vi.fn().mockResolvedValue({ items: [{ uuid: 'p1', metal: 'gold', amount_paise: 100000, frequency: 'daily', status: 'active', created_at: at }] }),
  withdrawals: vi.fn().mockResolvedValue({ items: [{ uuid: 'w1', status: 'expired', metal: 'gold', quantity_mg: 500, payout_type: 'coin', created_at: at }] }),
  transactions: vi.fn().mockResolvedValue({ items: [movement()] }),
  flags: vi.fn().mockResolvedValue({ items: [{ uuid: 'f1', rule: 'velocity', severity: 'high', status: 'open', created_at: at }] }),
});

function setup<T>(component: Type<T>, api: object, role: Role = 'owner') {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [
      provideRouter([]), { provide: CustomersApi, useValue: api }, { provide: StaffApi, useValue: {} }, markedTranslation(seen),
      { provide: ActivatedRoute, useValue: { snapshot: { paramMap: convertToParamMap({ uuid: 'c1' }) } } },
    ],
  });
  TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's', role } });
  const nav = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const f = TestBed.createComponent(component);
  return { f, el: f.nativeElement as HTMLElement, seen, nav };
}

const q = <E extends Element = HTMLElement>(el: Element, sel: string) => el.querySelector<E & HTMLElement>(sel)!;
const type = (el: Element, sel: string, v: string) => {
  const i = q<HTMLInputElement>(el, sel);
  i.value = v;
  i.dispatchEvent(new Event(i.tagName === 'SELECT' ? 'change' : 'input'));
};

describe('customer routes', () => {
  it('are browser rendered', () => {
    for (const path of ['admin/customers', 'admin/customers/:uuid']) {
      expect(routes.some((r) => r.path === path)).toBe(true);
      expect(serverRoutes.some((r) => r.path === path)).toBe(true);
    }
  });

  it('are linked for the owner and the accountant only', async () => {
    for (const [role, linked] of [['owner', true], ['accountant', true], ['counter_staff', false]] as const) {
      TestBed.resetTestingModule();
      const { f, el } = setup(StaffNavComponent, {}, role);
      await settle(f);
      expect(!!el.querySelector('a[href="/admin/customers"]'), role).toBe(linked);
    }
  });
});

describe('CustomersApi', () => {
  it('posts the filters in the body, so no name or number is in a URL', async () => {
    const call = vi.fn().mockResolvedValue({ items: [] });
    TestBed.configureTestingModule({ providers: [{ provide: StaffApi, useValue: { call } }] });
    const api = TestBed.inject(CustomersApi);
    await api.customers({ name: 'Asha', phone: '9876543210', kyc_tier: '', joined_from: '', joined_to: '' }, 'next');
    expect(call).toHaveBeenCalledWith('POST', '/v1/admin/customers/list', { name: 'Asha', phone: '9876543210', cursor: 'next' });
    await api.transactions({ from: '2026-12-01', to: '', type: '', metal: 'gold', customer: '' });
    expect(call).toHaveBeenLastCalledWith('GET', '/v1/admin/transactions?from=2026-12-01&metal=gold');
    await api.plans('c1', '', 10);
    expect(call).toHaveBeenLastCalledWith('GET', '/v1/admin/customers/c1/sips?limit=10');
    await api.flags('c1');
    expect(call).toHaveBeenLastCalledWith('GET', '/v1/admin/fraud/flags?customer=c1');
  });
});

describe('CustomersComponent', () => {
  it('lists customers and keeps the shown filter for the next page', async () => {
    const api = fakeApi();
    api.customers.mockResolvedValueOnce({ items: [row()] }).mockResolvedValueOnce({ items: [row()], next_cursor: 'n1' })
      .mockResolvedValueOnce({ items: [row({ uuid: 'c2', name: '' })] });
    const { f, el, seen } = setup(CustomersComponent, api);
    await settle(f);
    type(el, '#cust-name', ' Asha ');
    type(el, '#cust-kyc', 'full');
    q<HTMLFormElement>(el, 'form').dispatchEvent(new Event('submit'));
    await settle(f);
    type(el, '#cust-name', 'someone else');
    q<HTMLButtonElement>(el, 'button.more').click();
    await settle(f);
    expect(api.customers).toHaveBeenLastCalledWith({ name: 'Asha', phone: '', kyc_tier: 'full', joined_from: '', joined_to: '' }, 'n1');
    expect(el.querySelectorAll('tr[data-customer]')).toHaveLength(2);
    expect(el.querySelector('tr[data-customer="c2"]')!.textContent).toContain('⟦counter.noName⟧');
    expect(q(el, 'tr[data-customer="c1"] a').getAttribute('href')).toBe('/admin/customers/c1');
    expect(el.querySelector('button.more')).toBeNull();
    el.querySelectorAll('[data-value]').forEach((n) => (n.textContent = ''));
    expectAllTranslated(el, seen);
  });

  it('says so when nobody matches and when the role may not read', async () => {
    const api = fakeApi();
    api.customers.mockResolvedValueOnce({ items: [] }).mockRejectedValueOnce(new ApiError(403, 'forbidden'));
    const { f, el } = setup(CustomersComponent, api);
    await settle(f);
    expect(el.textContent).toContain('⟦customers.empty⟧');
    q<HTMLFormElement>(el, 'form').dispatchEvent(new Event('submit'));
    await settle(f);
    expect(q(el, '[role="alert"]').textContent).toContain('⟦customers.error.role⟧');
  });
});

describe('CustomerComponent', () => {
  it('shows the owner everything, and the full number only when asked', async () => {
    const api = fakeApi();
    api.customer.mockResolvedValue({ ...row(), email: 'a@example.test', address: '12 Temple Lane' });
    const { f, el, seen } = setup(CustomerComponent, api);
    await settle(f);
    await settle(f);
    expect(api.phone).not.toHaveBeenCalled();
    expect(q(el, 'dd.phone').textContent).toBe('******3210');
    expect(el.textContent).toContain('1.250 g');
    expect(el.querySelector('.withdrawals')!.textContent).toContain('⟦customers.withdrawal.expired⟧');
    expect(el.querySelector('.flags')!.textContent).toContain('⟦fraud.rule.velocity⟧');
    expect(el.querySelector('.transactions tr[data-transaction="t1"]')).not.toBeNull();
    // The customer's own list asks for theirs, short, and has no filters.
    expect(api.transactions).toHaveBeenCalledWith({ from: '', to: '', type: '', metal: '', customer: 'c1' }, '', 10);
    expect(el.querySelector('.transactions form')).toBeNull();

    q<HTMLButtonElement>(el, 'button.reveal').click();
    await settle(f);
    expect(api.phone).toHaveBeenCalledExactlyOnceWith('c1');
    expect(q(el, 'dd.phone').textContent).toBe('9876543210');
    expect(el.querySelector('button.reveal')).toBeNull();
    el.querySelectorAll('[data-value]').forEach((n) => (n.textContent = ''));
    expectAllTranslated(el, seen);
  });

  it('gives the accountant no full number and no flags', async () => {
    const api = fakeApi();
    const { f, el } = setup(CustomerComponent, api, 'accountant');
    await settle(f);
    await settle(f);
    expect(el.querySelector('button.reveal')).toBeNull();
    expect(el.querySelector('.flags')).toBeNull();
    expect(api.flags).not.toHaveBeenCalled();
    expect(el.querySelector('.plans li')).not.toBeNull();
  });

  it('asks for nothing more when the shop has no such customer', async () => {
    const api = fakeApi();
    api.customer.mockRejectedValue(new ApiError(404, 'customer_not_found'));
    const { f, el } = setup(CustomerComponent, api);
    await settle(f);
    expect(q(el, '[role="alert"]').textContent).toContain('⟦customers.error.notFound⟧');
    for (const call of [api.balances, api.plans, api.withdrawals, api.flags, api.transactions]) expect(call).not.toHaveBeenCalled();
  });
});

describe('TransactionListComponent', () => {
  it('filters, pages, and links each movement to its customer', async () => {
    const api = fakeApi();
    api.transactions.mockResolvedValueOnce({ items: [] }).mockResolvedValueOnce({ items: [movement()], next_cursor: 'n1' })
      .mockResolvedValueOnce({ items: [movement({ uuid: 't2', type: 'withdrawal', amount_paise: undefined, reversed: true })] });
    const { f, el, seen } = setup(TransactionListComponent, api);
    await settle(f);
    expect(el.textContent).toContain('⟦txnlist.empty⟧');
    type(el, '#list-from', '2026-12-01');
    type(el, '#list-type', 'buy_counter');
    type(el, '#list-metal', 'gold');
    q<HTMLFormElement>(el, 'form').dispatchEvent(new Event('submit'));
    await settle(f);
    q<HTMLButtonElement>(el, 'button.more').click();
    await settle(f);
    expect(api.transactions).toHaveBeenLastCalledWith({ from: '2026-12-01', to: '', type: 'buy_counter', metal: 'gold', customer: '' }, 'n1', 0);
    expect(q(el, 'tr[data-transaction="t1"] a').getAttribute('href')).toBe('/admin/customers/c1');
    const second = q(el, 'tr[data-transaction="t2"]');
    expect(second.textContent).toContain('⟦txnlist.reversed⟧');
    expect(second.textContent).not.toContain('₹');
    el.querySelectorAll('[data-value]').forEach((n) => (n.textContent = ''));
    expectAllTranslated(el, seen);
  });
});
