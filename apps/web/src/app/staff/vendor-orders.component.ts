import { Component, inject, signal } from '@angular/core';
import { formatMg } from '../core/money';
import { newKey } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ShopApi } from './shop-api';
import { VendorCounts, VendorOrder } from './shop-types';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

const KEYS = { forbidden: 'error.ownerOnly', vendor_order_not_failed: 'vendorOrders.notFailed' };

/** How long ago `from` was, in the largest unit that is at least one. */
export function ageOf(from: string, now: number): { n: number; unit: 'minutes' | 'hours' | 'days' } {
  const minutes = Math.max(0, Math.floor((now - Date.parse(from)) / 60_000));
  if (minutes < 60) return { n: minutes, unit: 'minutes' };
  if (minutes < 48 * 60) return { n: Math.floor(minutes / 60), unit: 'hours' };
  return { n: Math.floor(minutes / 1440), unit: 'days' };
}

/** Metal sold and not bought from the vendor yet. The owner can send a failed order again; the server decides who may. */
@Component({
  selector: 'app-vendor-orders',
  imports: [TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'vendorOrders.title' | t }}</h1>
      <p>{{ 'vendorOrders.help' | t }}</p>
      <app-error-banner [messageKey]="page.error()" />
      @if (sent()) {
        <p role="status">{{ 'vendorOrders.sent' | t }}</p>
      }
      <button type="button" class="refresh" [disabled]="page.busy()" (click)="load()">{{ 'shop.refresh' | t }}</button>
      @if (items(); as list) {
        @if (counts(); as c) {
          <dl class="cs-rows">
            <div><dt>{{ 'vendorOrders.status.pending' | t }}</dt><dd class="waiting" data-value>{{ c.waiting }}</dd></div>
            <div><dt>{{ 'vendorOrders.status.failed' | t }}</dt><dd class="failed" data-value>{{ c.failed }}</dd></div>
          </dl>
        }
        @if (!list.length) {
          <p>{{ 'vendorOrders.empty' | t }}</p>
        }
        @for (o of list; track o.uuid) {
          <section [attr.data-order]="o.uuid">
            <h2>{{ 'vendorOrders.status.' + o.status | t }} · {{ 'metal.' + o.metal | t }} <span data-value>{{ mg(o.quantity_mg) }}</span></h2>
            <dl class="cs-rows">
              <div><dt>{{ 'vendorOrders.sale' | t }}</dt><dd><code data-value>{{ o.transaction_uuid }}</code></dd></div>
              <div><dt>{{ 'vendorOrders.tries' | t }}</dt><dd data-value>{{ o.attempts }}</dd></div>
              <div>
                <dt>{{ 'vendorOrders.age' | t }}</dt>
                <dd>
                  <time [attr.datetime]="o.created_at">
                    <span data-value>{{ age(o).n }}</span> {{ 'vendorOrders.age.' + age(o).unit | t }}
                  </time>
                </dd>
              </div>
              @if (o.error_code) {
                <div><dt>{{ 'vendorOrders.problem' | t }}</dt><dd class="problem">{{ 'vendorOrders.problem.' + o.error_code | t }}</dd></div>
              }
            </dl>
            @if (o.status === 'failed') {
              <button type="button" class="retry" [disabled]="page.busy()" (click)="retry(o.uuid)">{{ 'vendorOrders.retry' | t }}</button>
            }
          </section>
        }
        @if (cursor()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'common.more' | t }}</button>
        }
      }
    </main>
  `,
  styles: `code { overflow-wrap: anywhere; }`,
})
export class VendorOrdersComponent {
  readonly items = signal<VendorOrder[] | null>(null);
  readonly counts = signal<VendorCounts | null>(null);
  readonly cursor = signal('');
  readonly sent = signal(false);
  readonly page = staffPage('/admin/vendor-orders');
  readonly mg = formatMg;
  private readonly api = inject(ShopApi);
  private now = Date.now();

  constructor() {
    if (this.page.open()) void this.load();
  }

  age(o: VendorOrder) {
    return ageOf(o.created_at, this.now);
  }

  async load(): Promise<void> {
    this.sent.set(false);
    await this.page.change(() => this.read());
  }

  async more(): Promise<void> {
    await this.page.change(async () => {
      const r = await this.api.vendorOrders(this.cursor());
      this.items.update((l) => [...(l ?? []), ...r.items]);
      this.counts.set(r.counts);
      this.cursor.set(r.next_cursor ?? '');
    });
  }

  async retry(uuid: string): Promise<void> {
    this.sent.set(false);
    await this.page.change(async () => {
      try {
        await this.api.retryVendorOrder(uuid, newKey());
        this.sent.set(true);
      } finally {
        // Also after a refusal: the order may have moved since the list was read.
        await this.read();
      }
    }, KEYS);
  }

  private async read(): Promise<void> {
    const r = await this.api.vendorOrders();
    this.now = Date.now();
    this.items.set(r.items);
    this.counts.set(r.counts);
    this.cursor.set(r.next_cursor ?? '');
  }
}
