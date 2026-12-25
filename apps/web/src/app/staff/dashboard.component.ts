import { Component, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { ApiError } from '../api/api-error';
import { formatMg, formatPaise } from '../core/money';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ShopApi } from './shop-api';
import { Metrics, VendorCounts } from './shop-types';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

/** Money and metal that moved today, this week, this month and this year. */
@Component({
  selector: 'app-dashboard',
  imports: [RouterLink, TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'metrics.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      <button type="button" class="refresh" [disabled]="page.busy()" (click)="load()">{{ 'shop.refresh' | t }}</button>
      @if (vendor(); as v) {
        @if (v.waiting || v.failed) {
          <section class="vendor">
            <h2><a routerLink="/admin/vendor-orders">{{ 'metrics.vendorOrders' | t }}</a></h2>
            <dl class="cs-rows">
              <div><dt>{{ 'vendorOrders.status.pending' | t }}</dt><dd class="waiting" data-value>{{ v.waiting }}</dd></div>
              <div><dt>{{ 'vendorOrders.status.failed' | t }}</dt><dd class="failed" data-value>{{ v.failed }}</dd></div>
            </dl>
          </section>
        }
      }
      @if (metrics(); as m) {
        @for (name of periods; track name) {
          <section [attr.data-period]="name">
            <h2>{{ 'metrics.' + name | t }}</h2>
            <dl class="cs-rows">
              <div><dt>{{ 'metrics.purchases' | t }}</dt><dd class="count">{{ m[name].purchases.count }}</dd></div>
              <div><dt>{{ 'shop.amount' | t }}</dt><dd class="amount">{{ paise(m[name].purchases.amount_paise) }}</dd></div>
              <div><dt>{{ 'metal.gold' | t }}</dt><dd class="gold">{{ mg(m[name].purchases.gold_mg) }}</dd></div>
              <div><dt>{{ 'metal.silver' | t }}</dt><dd class="silver">{{ mg(m[name].purchases.silver_mg) }}</dd></div>
            </dl>
            @if (m[name].by_type.length) {
              <div class="scroll" tabindex="0" role="region" [attr.aria-label]="'metrics.' + name | t">
                <table>
                  <thead>
                    <tr>
                      <th scope="col">{{ 'metrics.type' | t }}</th>
                      <th scope="col">{{ 'shop.metal' | t }}</th>
                      <th scope="col">{{ 'metrics.count' | t }}</th>
                      <th scope="col">{{ 'shop.amount' | t }}</th>
                      <th scope="col">{{ 'metrics.quantity' | t }}</th>
                      <th scope="col">{{ 'metrics.reversed' | t }}</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (r of m[name].by_type; track r.type + r.metal) {
                      <tr>
                        <td>{{ 'metrics.type.' + r.type | t }}</td>
                        <td>{{ 'metal.' + r.metal | t }}</td>
                        <td>{{ r.count }}</td>
                        <td>{{ r.type === 'withdrawal' && !r.amount_paise ? '' : paise(r.amount_paise) }}</td>
                        <td>{{ mg(r.quantity_mg) }}</td>
                        <td>{{ r.reversed_count }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </div>
            }
          </section>
        }
      }
    </main>
  `,
  styles: `.scroll { overflow-x: auto; } th, td { text-align: left; padding: 0.25rem 0.5rem; white-space: nowrap; }`,
})
export class DashboardComponent {
  readonly periods = ['today', 'week', 'month', 'year'] as const;
  readonly paise = formatPaise;
  readonly mg = formatMg;
  readonly metrics = signal<Metrics | null>(null);
  readonly vendor = signal<VendorCounts | null>(null);
  private readonly api = inject(ShopApi);
  readonly page = staffPage('/admin/dashboard');

  constructor() {
    if (this.page.open()) void this.load();
  }

  async load(): Promise<void> {
    await this.page.change(async () => {
      this.metrics.set(await this.api.metrics());
      this.vendor.set(await this.vendorCounts());
    });
  }

  /** Counter staff may see the dashboard but not the vendor orders: for them there is no count. */
  private async vendorCounts(): Promise<VendorCounts | null> {
    try {
      return (await this.api.vendorOrders()).counts;
    } catch (e) {
      if (e instanceof ApiError && e.status === 403) return null;
      throw e;
    }
  }
}
