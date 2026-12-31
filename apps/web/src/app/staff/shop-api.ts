import { inject, Injectable } from '@angular/core';
import { API_BASE_URL } from '../api/api-client';
import { StaffApi } from './staff-api';
import { PurchasePage, PurchaseRow } from '../core/purchases';
import { Metrics, NewStaff, Reversal, ShopExport, SipFilter, SipPage, SipSummary, StaffChange, StaffMember, VendorOrder, VendorOrderPage } from './shop-types';

/** The routes behind the shop screens. Every one is signed in as staff. */
@Injectable({ providedIn: 'root' })
export class ShopApi {
  private readonly api = inject(StaffApi);
  private readonly base = inject(API_BASE_URL);

  metrics(): Promise<Metrics> {
    return this.api.call<Metrics>('GET', '/v1/admin/metrics');
  }

  sips(filter: SipFilter, before = ''): Promise<SipPage> {
    const q = new URLSearchParams();
    if (filter.status) q.set('status', filter.status);
    if (filter.failing) q.set('failing', 'true');
    if (before) q.set('before', before);
    const query = q.toString();
    return this.api.call<SipPage>('GET', `/v1/admin/sips${query ? '?' + query : ''}`);
  }

  sipSummary(): Promise<SipSummary> {
    return this.api.call<SipSummary>('GET', '/v1/admin/sips/summary');
  }

  failedRefunds(cursor = ''): Promise<PurchasePage> {
    const after = cursor ? `&cursor=${encodeURIComponent(cursor)}` : '';
    return this.api.call<PurchasePage>('GET', `/v1/admin/purchases?state=refund_failed${after}`);
  }

  retryRefund(uuid: string, key: string): Promise<PurchaseRow> {
    return this.api.call<PurchaseRow>('POST', `/v1/admin/purchases/${encodeURIComponent(uuid)}/retry-refund`, undefined, {
      'Idempotency-Key': key,
    });
  }

  vendorOrders(cursor = ''): Promise<VendorOrderPage> {
    const query = cursor ? `?cursor=${encodeURIComponent(cursor)}` : '';
    return this.api.call<VendorOrderPage>('GET', `/v1/admin/vendor-orders${query}`);
  }

  retryVendorOrder(uuid: string, key: string): Promise<VendorOrder> {
    return this.api.call<VendorOrder>('POST', `/v1/admin/vendor-orders/${encodeURIComponent(uuid)}/retry`, undefined, {
      'Idempotency-Key': key,
    });
  }

  transactionsCsv(from: string, to: string): Promise<string> {
    return this.api.text(`/v1/admin/transactions/export?${new URLSearchParams({ from, to })}`);
  }

  /** Takes back a wrong credit with a new ledger entry. `key` stays the same while the same request is retried. */
  reverseTransaction(uuid: string, reason: string, key: string): Promise<Reversal> {
    return this.api.call<Reversal>('POST', `/v1/admin/transactions/${encodeURIComponent(uuid)}/reverse`, { reason }, { 'Idempotency-Key': key });
  }

  staff(): Promise<StaffMember[]> {
    return this.api.call<{ items: StaffMember[] }>('GET', '/v1/admin/staff').then((r) => r.items);
  }

  addStaff(s: NewStaff): Promise<StaffMember> {
    return this.api.call<StaffMember>('POST', '/v1/admin/staff', s);
  }

  changeStaff(uuid: string, change: StaffChange): Promise<StaffMember> {
    return this.api.call<StaffMember>('PATCH', `/v1/admin/staff/${encodeURIComponent(uuid)}`, change);
  }

  resetTwoFactor(uuid: string): Promise<void> {
    return this.api.call<void>('POST', `/v1/admin/staff/${encodeURIComponent(uuid)}/reset-totp`);
  }

  exports(): Promise<ShopExport[]> {
    return this.api.call<{ items: ShopExport[] }>('GET', '/v1/admin/exports').then((r) => r.items);
  }

  requestExport(key: string): Promise<ShopExport> {
    return this.api.call<ShopExport>('POST', '/v1/admin/exports', undefined, { 'Idempotency-Key': key });
  }

  export(uuid: string): Promise<ShopExport> {
    return this.api.call<ShopExport>('GET', `/v1/admin/exports/${encodeURIComponent(uuid)}`);
  }

  /** A link that works for a few minutes and needs no sign in: treat it like a password. */
  async exportLink(uuid: string): Promise<string> {
    const r = await this.api.call<{ url: string }>('POST', `/v1/admin/exports/${encodeURIComponent(uuid)}/link`);
    return this.base + r.url;
  }
}
