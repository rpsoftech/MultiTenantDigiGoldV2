import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { formatPaise } from '../core/money';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ShopApi } from './shop-api';
import { ShopSip, SipFilter, SipStatus, SipSummary } from './shop-types';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

/** Every SIP plan of the shop, and what is due today and tomorrow. */
@Component({
  selector: 'app-shop-sips',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'shopsip.title' | t }}</h1>
      <app-error-banner [messageKey]="summaryPage.error()" />
      <app-error-banner [messageKey]="page.error()" />
      @if (summary(); as s) {
        @for (day of days; track day) {
          <section [attr.data-day]="day">
            <h2>{{ 'shopsip.' + day | t }}</h2>
            <dl class="cs-rows">
              <div><dt>{{ 'shopsip.date' | t }}</dt><dd>{{ s[day].date }}</dd></div>
              <div><dt>{{ 'shopsip.debits' | t }}</dt><dd>{{ s[day].count }}</dd></div>
              <div><dt>{{ 'shop.amount' | t }}</dt><dd>{{ paise(s[day].amount_paise) }}</dd></div>
              @for (o of s[day].by_outcome; track o.outcome) {
                <div><dt>{{ 'shopsip.outcome.' + o.outcome | t }}</dt><dd>{{ o.count }} · {{ paise(o.amount_paise) }}</dd></div>
              }
            </dl>
          </section>
        }
      }
      <h2>{{ 'shopsip.plans' | t }}</h2>
      <form (submit)="$event.preventDefault(); load()" novalidate>
        <label for="sip-status">{{ 'shop.status' | t }}</label>
        <select id="sip-status" (change)="status.set($any($event.target).value)">
          <option value="">{{ 'shopsip.all' | t }}</option>
          @for (s of statuses; track s) {
            <option [value]="s" [selected]="s === status()">{{ 'shopsip.status.' + s | t }}</option>
          }
        </select>
        <label class="check">
          <input id="sip-failing" type="checkbox" [checked]="failing()" (change)="failing.set($any($event.target).checked)" />
          {{ 'shopsip.failing' | t }}
        </label>
        <button type="submit" [disabled]="page.busy()">{{ 'shop.show' | t }}</button>
      </form>
      @if (items(); as list) {
        @if (!list.length) {
          <p>{{ 'shopsip.empty' | t }}</p>
        } @else {
          <div class="scroll" tabindex="0" role="region" [attr.aria-label]="'shopsip.plans' | t">
            <table>
              <thead>
                <tr>
                  <th scope="col">{{ 'shopsip.customer' | t }}</th>
                  <th scope="col">{{ 'shop.metal' | t }}</th>
                  <th scope="col">{{ 'shop.amount' | t }}</th>
                  <th scope="col">{{ 'shopsip.frequency' | t }}</th>
                  <th scope="col">{{ 'shop.status' | t }}</th>
                  <th scope="col">{{ 'shopsip.failures' | t }}</th>
                  <th scope="col">{{ 'shopsip.next' | t }}</th>
                  <th scope="col">{{ 'shopsip.last' | t }}</th>
                </tr>
              </thead>
              <tbody>
                @for (p of list; track p.uuid) {
                  <tr [attr.data-sip]="p.uuid">
                    <td data-value>{{ p.customer_name }} {{ p.customer_phone }}</td>
                    <td>{{ 'metal.' + p.metal | t }}</td>
                    <td>{{ paise(p.amount_paise) }}</td>
                    <td>{{ 'shopsip.frequency.' + p.frequency | t }} {{ p.run_time }}</td>
                    <td>{{ 'shopsip.status.' + p.status | t }}</td>
                    <td>{{ p.failure_count }}</td>
                    <td>
                      @if (p.next_run_at) {
                        <time>{{ p.next_run_at | date: 'd MMM y, HH:mm' : '+0530' }}</time>
                      }
                    </td>
                    <td>
                      @if (p.last_outcome) {
                        {{ 'shopsip.outcome.' + p.last_outcome | t }}
                      }
                    </td>
                  </tr>
                }
              </tbody>
            </table>
          </div>
        }
        @if (next()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'shopsip.more' | t }}</button>
        }
      }
    </main>
  `,
  styles: `
    .check { font-weight: 400; } .check input { display: inline; width: auto; margin-right: 0.5rem; }
    .scroll { overflow-x: auto; } th, td { text-align: left; padding: 0.25rem 0.5rem; white-space: nowrap; }
  `,
})
export class ShopSipsComponent {
  readonly days = ['today', 'tomorrow'] as const;
  readonly statuses: SipStatus[] = ['active', 'paused', 'cancelled'];
  readonly paise = formatPaise;
  readonly summary = signal<SipSummary | null>(null);
  readonly items = signal<ShopSip[] | null>(null);
  readonly next = signal('');
  readonly status = signal<SipStatus | ''>('');
  readonly failing = signal(false);
  /** The filter the shown list was made with: the next page must use the same one, whatever the form says now. */
  private shown: SipFilter = { status: '', failing: false };
  private readonly api = inject(ShopApi);
  readonly page = staffPage('/admin/sips');
  /** The summary loads beside the list: each keeps its own error, so neither wipes the other's. */
  readonly summaryPage = staffPage('/admin/sips');

  constructor() {
    if (!this.page.open()) return;
    void this.summaryPage.attempt(async () => this.summary.set(await this.api.sipSummary()));
    void this.load();
  }

  async load(): Promise<void> {
    await this.page.change(async () => {
      const filter = { status: this.status(), failing: this.failing() };
      const r = await this.api.sips(filter);
      this.shown = filter;
      this.items.set(r.items);
      this.next.set(r.next_before);
    });
  }

  async more(): Promise<void> {
    await this.page.change(async () => {
      const r = await this.api.sips(this.shown, this.next());
      this.items.update((l) => [...(l ?? []), ...r.items]);
      this.next.set(r.next_before);
    });
  }
}
