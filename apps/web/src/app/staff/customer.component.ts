import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { ActivatedRoute, RouterLink } from '@angular/router';
import { formatMg, formatPaise } from '../core/money';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { CustomersApi } from './customers-api';
import { Balances, CustomerPlan, CustomerView, CustomerWithdrawal } from './customers-types';
import { FraudFlag } from './fraud-types';
import { pagedList } from './paged-list';
import { StaffAuthService } from './staff-auth.service';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';
import { TransactionListComponent } from './transaction-list.component';

const KEYS = { customer_not_found: 'customers.error.notFound', forbidden: 'customers.error.role' };
/** Each part of the page starts short. */
const SHORT = 10;

/** One customer: who they are, what they hold and what they did. Flags and the full number are for the owner. */
@Component({
  selector: 'app-customer',
  imports: [DatePipe, RouterLink, TranslatePipe, ErrorBannerComponent, StaffNavComponent, TransactionListComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <p><a routerLink="/admin/customers">{{ 'customers.back' | t }}</a></p>
      <h1>{{ 'customers.one' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (view(); as c) {
        <dl class="cs-rows profile">
          <div>
            <dt>{{ 'counter.name' | t }}</dt>
            @if (c.name) {
              <dd data-value>{{ c.name }}</dd>
            } @else {
              <dd>{{ 'counter.noName' | t }}</dd>
            }
          </div>
          <div><dt>{{ 'counter.phone' | t }}</dt><dd class="phone" data-value>{{ phone() || c.phone_masked }}</dd></div>
          <div><dt>{{ 'counter.kyc' | t }}</dt><dd>{{ 'counter.kyc.' + c.kyc_tier | t }}</dd></div>
          <div><dt>{{ 'customers.joined' | t }}</dt><dd><time>{{ c.joined_at | date: 'd MMM y' : '+0530' }}</time></dd></div>
          @if (c.email) {
            <div><dt>{{ 'customers.email' | t }}</dt><dd data-value>{{ c.email }}</dd></div>
          }
          @if (c.address) {
            <div><dt>{{ 'customers.address' | t }}</dt><dd data-value>{{ c.address }}</dd></div>
          }
        </dl>
        @if (owner && !phone()) {
          <button type="button" class="reveal" [disabled]="page.busy()" (click)="reveal()">{{ 'customers.reveal' | t }}</button>
          <p>{{ 'customers.revealNote' | t }}</p>
        }
        @if (balances(); as b) {
          <h2>{{ 'customers.balances' | t }}</h2>
          <dl class="cs-rows balances">
            <div><dt>{{ 'metal.gold' | t }}</dt><dd>{{ mg(b.gold_mg) }}</dd></div>
            <div><dt>{{ 'metal.silver' | t }}</dt><dd>{{ mg(b.silver_mg) }}</dd></div>
          </dl>
        }

        <section class="transactions">
          <h2>{{ 'customers.transactions' | t }}</h2>
          <app-transaction-list [customer]="uuid" />
        </section>

        <section class="plans">
          <h2>{{ 'customers.plans' | t }}</h2>
          <app-error-banner [messageKey]="plans.page.error()" />
          @if (plans.items(); as rows) {
            @if (!rows.length) {
              <p>{{ 'shopsip.empty' | t }}</p>
            }
            <ul>
              @for (p of rows; track p.uuid) {
                <li>
                  {{ 'metal.' + p.metal | t }} · {{ paise(p.amount_paise) }} · {{ 'shopsip.frequency.' + p.frequency | t }} ·
                  {{ 'shopsip.status.' + p.status | t }}
                </li>
              }
            </ul>
            @if (plans.next()) {
              <button type="button" class="more" [disabled]="plans.page.busy()" (click)="plans.more()">{{ 'common.more' | t }}</button>
            }
          }
        </section>

        <section class="withdrawals">
          <h2>{{ 'menu.withdrawals' | t }}</h2>
          <app-error-banner [messageKey]="withdrawals.page.error()" />
          @if (withdrawals.items(); as rows) {
            @if (!rows.length) {
              <p>{{ 'customers.noWithdrawals' | t }}</p>
            }
            <ul>
              @for (w of rows; track w.uuid) {
                <li>
                  <time>{{ w.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time> · {{ 'metal.' + w.metal | t }} ·
                  {{ mg(w.quantity_mg) }} · {{ 'payout.' + w.payout_type | t }} · {{ 'customers.withdrawal.' + w.status | t }}
                </li>
              }
            </ul>
            @if (withdrawals.next()) {
              <button type="button" class="more" [disabled]="withdrawals.page.busy()" (click)="withdrawals.more()">{{ 'common.more' | t }}</button>
            }
          }
        </section>

        @if (owner) {
          <section class="flags">
            <h2>{{ 'customers.flags' | t }}</h2>
            <app-error-banner [messageKey]="flags.page.error()" />
            @if (flags.items(); as rows) {
              @if (!rows.length) {
                <p>{{ 'customers.noFlags' | t }}</p>
              } @else {
                <ul>
                  @for (f of rows; track f.uuid) {
                    <li>
                      <time>{{ f.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time> · {{ 'fraud.rule.' + f.rule | t }} ·
                      {{ 'fraud.severity.' + f.severity | t }} · {{ 'fraud.status.' + f.status | t }}
                    </li>
                  }
                </ul>
                <p><a routerLink="/admin/fraud">{{ 'customers.reviewFlags' | t }}</a></p>
              }
              @if (flags.next()) {
                <button type="button" class="more" [disabled]="flags.page.busy()" (click)="flags.more()">{{ 'common.more' | t }}</button>
              }
            }
          </section>
        }
      }
    </main>
  `,
  styles: `
    dd { text-align: right; overflow-wrap: anywhere; min-width: 0; } dt { margin-right: 1rem; }
    li { padding: 0.25rem 0; }
  `,
})
export class CustomerComponent {
  readonly uuid = inject(ActivatedRoute).snapshot.paramMap.get('uuid') ?? '';
  readonly owner = inject(StaffAuthService).role() === 'owner';
  readonly view = signal<CustomerView | null>(null);
  readonly balances = signal<Balances | null>(null);
  /** The full number, once the owner asked for it. */
  readonly phone = signal('');
  readonly mg = formatMg;
  readonly paise = formatPaise;
  private readonly api = inject(CustomersApi);
  readonly page = staffPage('/admin/customers');
  readonly plans = pagedList<CustomerPlan, void>('/admin/customers', (_, cursor) => this.api.plans(this.uuid, cursor, SHORT), KEYS);
  readonly withdrawals = pagedList<CustomerWithdrawal, void>('/admin/customers', (_, cursor) => this.api.withdrawals(this.uuid, cursor, SHORT), KEYS);
  readonly flags = pagedList<FraudFlag, void>('/admin/customers', (_, cursor) => this.api.flags(this.uuid, cursor, SHORT), KEYS);

  constructor() {
    if (this.page.open()) void this.load();
  }

  async reveal(): Promise<void> {
    await this.page.change(async () => this.phone.set(await this.api.phone(this.uuid)), KEYS);
  }

  /** The customer first: when there is none, nothing else is asked for. */
  private async load(): Promise<void> {
    await this.page.attempt(async () => {
      this.view.set(await this.api.customer(this.uuid));
      void this.plans.load();
      void this.withdrawals.load();
      if (this.owner) void this.flags.load();
      this.balances.set(await this.api.balances(this.uuid));
    }, KEYS);
  }
}
