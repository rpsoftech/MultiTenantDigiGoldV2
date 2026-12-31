import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { formatMg, formatPaise } from '../core/money';
import { PurchaseRow } from '../core/purchases';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { CustomerExtraApi } from './customer-extra-api';
import { CustomerLinksComponent } from './customer-links.component';
import { customerScreen } from './customer-screen';

/** The customer's online purchases, so a payment that is waiting or refunded can be found again. */
@Component({
  selector: 'app-purchases',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, CustomerLinksComponent],
  template: `
    <main class="cs">
      <app-customer-links />
      <h1>{{ 'purchases.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (items(); as list) {
        @if (!list.length) {
          <p>{{ 'purchases.empty' | t }}</p>
        }
        @for (p of list; track p.uuid) {
          <section [attr.data-purchase]="p.uuid">
            <h2>{{ 'purchases.state.' + p.state | t }}</h2>
            <p><time>{{ p.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time> · {{ 'metal.' + p.metal | t }} ·
              {{ mg(p.quantity_mg) }} · {{ money(p.amount_paise) }}</p>
          </section>
        }
        @if (cursor()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'common.more' | t }}</button>
        }
      }
    </main>
  `,
})
export class PurchasesComponent {
  readonly items = signal<PurchaseRow[] | null>(null);
  readonly cursor = signal('');
  readonly page = customerScreen('/purchases');
  readonly mg = formatMg;
  readonly money = formatPaise;
  private readonly api = inject(CustomerExtraApi);

  constructor() {
    if (!this.page.open()) return;
    void this.page.attempt(async () => {
      const r = await this.api.purchases();
      this.items.set(r.items);
      this.cursor.set(r.next_cursor ?? '');
    });
  }

  async more(): Promise<void> {
    await this.page.change(async () => {
      const r = await this.api.purchases(this.cursor());
      this.items.update((l) => [...(l ?? []), ...r.items]);
      this.cursor.set(r.next_cursor ?? '');
    });
  }
}
