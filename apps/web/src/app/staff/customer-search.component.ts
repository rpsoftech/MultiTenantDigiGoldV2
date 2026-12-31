import { Component, DestroyRef, inject, input, output, signal } from '@angular/core';
import { ApiError } from '../api/api-error';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { AddCustomerComponent } from './add-customer.component';
import { CounterApi } from './counter-api';
import { SEARCH_ERRORS } from './counter-errors';
import { CustomerMatch } from './counter-types';
import { staffPage } from './staff-page';

/**
 * Staff find a customer by their full phone number, and add one the shop does not have yet. The answer is masked;
 * `picked` is null while no one is found.
 */
@Component({
  selector: 'app-customer-search',
  imports: [TranslatePipe, ErrorBannerComponent, AddCustomerComponent],
  template: `
    <form class="search" (submit)="$event.preventDefault(); search()" novalidate>
      <label for="cc-phone">{{ 'counter.searchPhone' | t }}</label>
      <input id="cc-phone" type="tel" inputmode="tel" autocomplete="off" [readOnly]="locked()" [value]="phone()" (input)="typed($any($event.target).value)" />
      <button type="submit" [disabled]="page.busy() || locked()">{{ 'counter.search' | t }}</button>
    </form>
    <app-error-banner [messageKey]="page.error()" />
    @if (missing(); as number) {
      <app-add-customer [phone]="number" (started)="page.error.set(null)" (added)="add($event)" />
    }
    @if (match(); as m) {
      <dl class="cs-rows match">
        <div>
          <dt>{{ 'counter.name' | t }}</dt>
          @if (m.name_masked) {
            <dd data-value>{{ m.name_masked }}</dd>
          } @else {
            <dd>{{ 'counter.noName' | t }}</dd>
          }
        </div>
        <div><dt>{{ 'counter.phone' | t }}</dt><dd data-value>{{ m.phone_masked }}</dd></div>
        <div><dt>{{ 'counter.kyc' | t }}</dt><dd>{{ 'counter.kyc.' + m.kyc_tier | t }}</dd></div>
      </dl>
    }
  `,
})
export class CustomerSearchComponent {
  /** True while the screen is sending something for the customer on it: no other one is searched for then. */
  readonly locked = input(false);
  readonly picked = output<CustomerMatch | null>();
  readonly phone = signal('');
  readonly match = signal<CustomerMatch | null>(null);
  /** The searched number that has no account, while it is still the one on screen. */
  readonly missing = signal<string | null>(null);
  readonly page = staffPage('/admin/counter');
  private readonly api = inject(CounterApi);
  private gone = false;

  constructor() {
    inject(DestroyRef).onDestroy(() => (this.gone = true));
  }

  /** A changed number is no longer the customer on screen. */
  typed(value: string): void {
    this.phone.set(value);
    this.page.error.set(null);
    this.missing.set(null);
    if (this.match()) this.pick(null);
  }

  async search(): Promise<void> {
    if (this.page.busy() || this.locked()) return;
    this.pick(null);
    this.missing.set(null);
    const phone = this.phone().trim();
    if (!phone) return this.page.error.set('counter.error.phone');
    await this.page.change(async () => {
      // An answer or a refusal for a number that was changed meanwhile, or for a form no longer shown, is dropped.
      const current = () => !this.gone && this.phone().trim() === phone;
      try {
        const match = await this.api.searchCustomer(phone);
        if (current()) this.pick(match);
      } catch (e) {
        if (!current()) return;
        if (e instanceof ApiError && e.code === 'customer_not_found') this.missing.set(phone);
        throw e;
      }
    }, SEARCH_ERRORS);
  }

  /** The account just made, or found while adding, is the customer on screen. */
  add(match: CustomerMatch): void {
    this.missing.set(null);
    this.page.error.set(null);
    this.pick(match);
  }

  private pick(match: CustomerMatch | null): void {
    this.match.set(match);
    this.picked.emit(match);
  }
}
