import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { formatPaise } from '../core/money';
import { PurchaseRow } from '../core/purchases';
import { newKey } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ShopApi } from './shop-api';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

const KEYS = { forbidden: 'error.ownerOnly', no_failed_refund: 'refunds.nothing' };

/** Payments the gateway did not give back. The owner can ask it again; the server decides who may. */
@Component({
  selector: 'app-failed-refunds',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'refunds.title' | t }}</h1>
      <p>{{ 'refunds.help' | t }}</p>
      <app-error-banner [messageKey]="page.error()" />
      @if (sent()) {
        <p role="status">{{ 'refunds.sent' | t }}</p>
      }
      <button type="button" class="refresh" [disabled]="page.busy()" (click)="load()">{{ 'shop.refresh' | t }}</button>
      @if (items(); as list) {
        @if (!list.length) {
          <p>{{ 'refunds.empty' | t }}</p>
        }
        @for (p of list; track p.uuid) {
          <section [attr.data-purchase]="p.uuid">
            <p><time>{{ p.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time> · {{ 'metal.' + p.metal | t }}</p>
            @for (x of p.payments; track x.uuid) {
              @if (x.status === 'refund_failed') {
                <p>{{ money(x.amount_paise) }} · <code data-value>{{ x.provider_payment_id }}</code></p>
              }
            }
            <button type="button" class="retry" [disabled]="page.busy()" (click)="retry(p.uuid)">{{ 'refunds.retry' | t }}</button>
          </section>
        }
        @if (cursor()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'common.more' | t }}</button>
        }
      }
    </main>
  `,
})
export class FailedRefundsComponent {
  readonly items = signal<PurchaseRow[] | null>(null);
  readonly cursor = signal('');
  readonly sent = signal(false);
  readonly page = staffPage('/admin/refunds');
  readonly money = formatPaise;
  private readonly api = inject(ShopApi);

  constructor() {
    if (this.page.open()) void this.load();
  }

  async load(): Promise<void> {
    this.sent.set(false);
    await this.page.change(() => this.read());
  }

  async more(): Promise<void> {
    await this.page.change(async () => {
      const r = await this.api.failedRefunds(this.cursor());
      this.items.update((l) => [...(l ?? []), ...r.items]);
      this.cursor.set(r.next_cursor ?? '');
    });
  }

  async retry(uuid: string): Promise<void> {
    this.sent.set(false);
    await this.page.change(async () => {
      await this.api.retryRefund(uuid, newKey());
      this.sent.set(true);
      await this.read();
    }, KEYS);
  }

  private async read(): Promise<void> {
    const r = await this.api.failedRefunds();
    this.items.set(r.items);
    this.cursor.set(r.next_cursor ?? '');
  }
}
