import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { ApiError } from '../api/api-error';
import { formatMg, formatPaise, rupeesToPaise } from '../core/money';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { CounterApi } from './counter-api';
import { CLOSED_CODES, COUNTER_ERRORS } from './counter-errors';
import { CounterCredit, CustomerMatch } from './counter-types';
import { CustomerSearchComponent } from './customer-search.component';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';
import { Metal } from './staff-types';

/** Staff credit metal to a customer who paid at the counter. The server prices it; this screen only shows the answer. */
@Component({
  selector: 'app-counter-credit',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent, CustomerSearchComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'counter.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (credit(); as c) {
        <dl class="cs-rows">
          <div><dt>{{ 'counter.id' | t }}</dt><dd data-value>{{ c.uuid }}</dd></div>
          <div><dt>{{ 'counter.status' | t }}</dt><dd class="status">{{ 'counter.status.' + c.status | t }}</dd></div>
          <div><dt>{{ 'counter.customer' | t }}</dt><dd data-value>{{ c.customer_uuid }}</dd></div>
          @if (customer(); as m) {
            @if (m.uuid === c.customer_uuid) {
              <div class="searched"><dt>{{ 'counter.phone' | t }}</dt><dd data-value>{{ m.name_masked }} {{ m.phone_masked }}</dd></div>
            }
          }
          <div><dt>{{ 'counter.metal' | t }}</dt><dd>{{ 'metal.' + c.metal | t }}</dd></div>
          <div><dt>{{ 'counter.value' | t }}</dt><dd>{{ paise(c.amount_paise) }}</dd></div>
          <div><dt>{{ 'counter.discountRow' | t }}</dt><dd>{{ paise(c.discount_paise) }}</dd></div>
          <div><dt>{{ 'counter.payable' | t }}</dt><dd class="payable">{{ paise(c.payable_paise) }}</dd></div>
          <div><dt>{{ 'counter.quantity' | t }}</dt><dd>{{ mg(c.quantity_mg) }}</dd></div>
          <div><dt>{{ 'counter.rate' | t }}</dt><dd>{{ paise(c.rate_paise_g) }}</dd></div>
          @if (c.status === 'pending') {
            <div><dt>{{ 'counter.expires' | t }}</dt><dd><time>{{ c.expires_at | date: 'h:mm:ss a' : '+0530' }}</time></dd></div>
          }
          @if (c.balance_mg !== undefined) {
            <div><dt>{{ 'counter.balance' | t }}</dt><dd>{{ mg(c.balance_mg) }}</dd></div>
          }
          @if (c.transaction_uuid) {
            <div><dt>{{ 'counter.transaction' | t }}</dt><dd data-value>{{ c.transaction_uuid }}</dd></div>
          }
        </dl>
        @if (c.status === 'pending') {
          <form class="confirm" (submit)="$event.preventDefault(); confirm(c.uuid)" novalidate>
            <label for="cc-code">{{ 'counter.code' | t }}</label>
            <input id="cc-code" inputmode="numeric" maxlength="6" autocomplete="off" [value]="code()" (input)="code.set($any($event.target).value)" />
            <button type="submit" [disabled]="page.busy()">{{ 'counter.confirm' | t }}</button>
            <button type="button" class="secondary cancel" [disabled]="page.busy()" (click)="cancel(c.uuid)">{{ 'counter.cancel' | t }}</button>
          </form>
        }
        <button type="button" class="refresh" [disabled]="page.busy()" (click)="load(c.uuid)">{{ 'counter.refresh' | t }}</button>
        <button type="button" class="secondary new" [disabled]="page.busy()" (click)="clear()">{{ 'counter.new' | t }}</button>
      } @else {
        <app-customer-search [locked]="page.busy()" (picked)="pick($event)" />
        <form class="create" (submit)="$event.preventDefault(); create()" novalidate>
          <label for="cc-metal">{{ 'counter.metal' | t }}</label>
          <select id="cc-metal" (change)="metal.set($any($event.target).value)">
            @for (m of metals; track m) {
              <option [value]="m" [selected]="m === metal()">{{ 'metal.' + m | t }}</option>
            }
          </select>
          <label for="cc-amount">{{ 'counter.amount' | t }}</label>
          <input id="cc-amount" inputmode="decimal" autocomplete="off" [value]="amount()" (input)="amount.set($any($event.target).value)" />
          <label for="cc-discount">{{ 'counter.discount' | t }}</label>
          <input id="cc-discount" inputmode="decimal" autocomplete="off" [value]="discount()" (input)="discount.set($any($event.target).value)" />
          <button type="submit" [disabled]="page.busy()">{{ 'counter.create' | t }}</button>
        </form>
        <h2>{{ 'counter.lookupTitle' | t }}</h2>
        <form class="lookup" (submit)="$event.preventDefault(); find()" novalidate>
          <label for="cc-find">{{ 'counter.creditId' | t }}</label>
          <input id="cc-find" autocomplete="off" [value]="wanted()" (input)="wanted.set($any($event.target).value)" />
          <button type="submit" [disabled]="page.busy()">{{ 'counter.lookup' | t }}</button>
        </form>
      }
    </main>
  `,
})
export class CounterCreditComponent {
  readonly metals = ['gold', 'silver'] as const;
  readonly paise = formatPaise;
  readonly mg = formatMg;
  readonly customer = signal<CustomerMatch | null>(null);
  readonly metal = signal<Metal>('gold');
  readonly amount = signal('');
  readonly discount = signal('');
  readonly wanted = signal('');
  readonly code = signal('');
  readonly credit = signal<CounterCredit | null>(null);
  private readonly api = inject(CounterApi);
  readonly page = staffPage('/admin/counter');

  constructor() {
    this.page.open();
  }

  pick(match: CustomerMatch | null): void {
    this.customer.set(match);
    // A new search or a new answer: what was said about the last one no longer holds.
    this.page.error.set(null);
  }

  async create(): Promise<void> {
    const customer_uuid = this.customer()?.uuid;
    if (!customer_uuid) return this.page.error.set('counter.error.customer');
    const amount_paise = rupeesToPaise(this.amount());
    if (amount_paise === null) return this.page.error.set('counter.error.amount');
    const typed = this.discount().trim();
    const discount_paise = /^0*(\.0{1,2})?$/.test(typed) ? 0 : rupeesToPaise(typed);
    if (discount_paise === null || discount_paise >= amount_paise) return this.page.error.set('counter.error.discount');
    await this.page.change(async () => {
      this.show(await this.api.createCredit({ customer_uuid, metal: this.metal(), amount_paise, discount_paise }));
    }, COUNTER_ERRORS);
  }

  async find(): Promise<void> {
    const uuid = this.wanted().trim();
    if (!uuid) return this.page.error.set('counter.error.creditId');
    await this.load(uuid);
  }

  async load(uuid: string): Promise<void> {
    await this.page.change(async () => this.show(await this.api.credit(uuid)), COUNTER_ERRORS);
  }

  async confirm(uuid: string): Promise<void> {
    const code = this.code().trim();
    if (!/^\d{6}$/.test(code)) return this.page.error.set('counter.error.code');
    await this.page.change(() => this.act(uuid, () => this.api.confirmCredit(uuid, code)), COUNTER_ERRORS);
  }

  async cancel(uuid: string): Promise<void> {
    await this.page.change(() => this.act(uuid, () => this.api.cancelCredit(uuid)), COUNTER_ERRORS);
  }

  clear(): void {
    // An answer on its way would put the old credit back.
    if (this.page.busy()) return;
    this.credit.set(null);
    this.page.error.set(null);
    this.customer.set(null);
    this.amount.set('');
    this.discount.set('');
    this.wanted.set('');
    this.code.set('');
  }

  private show(c: CounterCredit): void {
    this.credit.set(c);
    this.code.set('');
  }

  private async act(uuid: string, write: () => Promise<CounterCredit>): Promise<void> {
    try {
      this.show(await write());
    } catch (e) {
      // Closed meanwhile: show what it is now. The first error is still the one reported.
      if (e instanceof ApiError && CLOSED_CODES.includes(e.code)) {
        this.code.set('');
        await this.api.credit(uuid).then((c) => this.show(c), () => undefined);
      }
      throw e;
    }
  }
}
