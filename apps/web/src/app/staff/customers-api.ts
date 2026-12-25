import { inject, Injectable } from '@angular/core';
import {
  Balances, CustomerFilter, CustomerPlan, CustomerRow, CustomerView, CustomerWithdrawal, Page, ShopTransaction, TransactionFilter,
} from './customers-types';
import { FlagPage } from './fraud-types';
import { StaffApi } from './staff-api';

const BASE = '/v1/admin/customers';

/** Only what was filled in is sent. */
function filled(values: object): Record<string, string> {
  return Object.fromEntries(Object.entries(values).filter(([, v]) => v !== '' && v !== undefined).map(([k, v]) => [k, String(v)]));
}

function query(values: object): string {
  const q = new URLSearchParams(filled(values)).toString();
  return q ? `?${q}` : '';
}

/** The shop's read side of its customers. Signing in and refreshing stay in {@link StaffApi}. */
@Injectable({ providedIn: 'root' })
export class CustomersApi {
  private readonly staff = inject(StaffApi);

  /** A POST, so that a name or a number never lands in a URL. */
  customers(filter: CustomerFilter, cursor = ''): Promise<Page<CustomerRow>> {
    return this.staff.call<Page<CustomerRow>>('POST', `${BASE}/list`, filled({ ...filter, cursor }));
  }

  customer(uuid: string): Promise<CustomerView> {
    return this.staff.call<CustomerView>('GET', `${BASE}/${encodeURIComponent(uuid)}`);
  }

  /** Owner only. The server records every call. */
  async phone(uuid: string): Promise<string> {
    const r = await this.staff.call<{ phone: string }>('POST', `${BASE}/${encodeURIComponent(uuid)}/phone`);
    return r.phone;
  }

  balances(uuid: string): Promise<Balances> {
    return this.staff.call<Balances>('GET', `${BASE}/${encodeURIComponent(uuid)}/balances`);
  }

  plans(uuid: string, cursor = '', limit = 0): Promise<Page<CustomerPlan>> {
    return this.staff.call<Page<CustomerPlan>>('GET', `${BASE}/${encodeURIComponent(uuid)}/sips${query({ cursor, limit: limit || '' })}`);
  }

  withdrawals(uuid: string, cursor = '', limit = 0): Promise<Page<CustomerWithdrawal>> {
    return this.staff.call<Page<CustomerWithdrawal>>('GET', `${BASE}/${encodeURIComponent(uuid)}/withdrawals${query({ cursor, limit: limit || '' })}`);
  }

  transactions(filter: TransactionFilter, cursor = '', limit = 0): Promise<Page<ShopTransaction>> {
    return this.staff.call<Page<ShopTransaction>>('GET', `/v1/admin/transactions${query({ ...filter, cursor, limit: limit || '' })}`);
  }

  /** Owner only. */
  flags(customer: string, cursor = '', limit = 0): Promise<FlagPage> {
    return this.staff.call<FlagPage>('GET', `/v1/admin/fraud/flags${query({ customer, cursor, limit: limit || '' })}`);
  }
}
