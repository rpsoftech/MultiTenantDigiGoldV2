import { DatePipe } from '@angular/common';
import { Component, inject, signal, WritableSignal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { CustomersApi } from './customers-api';
import { CustomerFilter, CustomerRow, KycTier } from './customers-types';
import { pagedList } from './paged-list';
import { StaffNavComponent } from './staff-nav.component';

/** Every customer of the shop, newest first, for the owner and the accountant. Numbers are masked. */
@Component({
  selector: 'app-customers',
  imports: [DatePipe, RouterLink, TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'customers.title' | t }}</h1>
      <form (submit)="$event.preventDefault(); show()" novalidate>
        <label for="cust-name">{{ 'customers.name' | t }}</label>
        <input id="cust-name" type="text" maxlength="100" autocomplete="off" [value]="name()" (input)="set(name, $event)" />
        <label for="cust-phone">{{ 'customers.phone' | t }}</label>
        <input id="cust-phone" type="tel" inputmode="tel" autocomplete="off" [value]="phone()" (input)="set(phone, $event)" />
        <label for="cust-kyc">{{ 'counter.kyc' | t }}</label>
        <select id="cust-kyc" (change)="tier.set($any($event.target).value)">
          <option value="">{{ 'txnlist.any' | t }}</option>
          @for (k of tiers; track k) {
            <option [value]="k">{{ 'counter.kyc.' + k | t }}</option>
          }
        </select>
        <label for="cust-from">{{ 'customers.joinedFrom' | t }}</label>
        <input id="cust-from" type="date" [value]="from()" (input)="set(from, $event)" />
        <label for="cust-to">{{ 'customers.joinedTo' | t }}</label>
        <input id="cust-to" type="date" [value]="to()" (input)="set(to, $event)" />
        <button type="submit" [disabled]="list.page.busy()">{{ 'shop.show' | t }}</button>
      </form>
      <app-error-banner [messageKey]="list.page.error()" />
      @if (list.items(); as rows) {
        @if (!rows.length) {
          <p>{{ 'customers.empty' | t }}</p>
        } @else {
          <div class="scroll" tabindex="0" role="region" [attr.aria-label]="'customers.title' | t">
            <table class="cs-table">
              <thead>
                <tr>
                  <th scope="col">{{ 'counter.name' | t }}</th>
                  <th scope="col">{{ 'counter.phone' | t }}</th>
                  <th scope="col">{{ 'counter.kyc' | t }}</th>
                  <th scope="col">{{ 'customers.joined' | t }}</th>
                </tr>
              </thead>
              <tbody>
                @for (c of rows; track c.uuid) {
                  <tr [attr.data-customer]="c.uuid">
                    <td>
                      <a [routerLink]="['/admin/customers', c.uuid]">
                        @if (c.name) {
                          <span data-value>{{ c.name }}</span>
                        } @else {
                          {{ 'counter.noName' | t }}
                        }
                      </a>
                    </td>
                    <td data-value>{{ c.phone_masked }}</td>
                    <td>{{ 'counter.kyc.' + c.kyc_tier | t }}</td>
                    <td><time>{{ c.joined_at | date: 'd MMM y' : '+0530' }}</time></td>
                  </tr>
                }
              </tbody>
            </table>
          </div>
        }
        @if (list.next()) {
          <button type="button" class="more" [disabled]="list.page.busy()" (click)="list.more()">{{ 'common.more' | t }}</button>
        }
      }
    </main>
  `,
  styles: `
    .scroll { overflow-x: auto; } th, td { white-space: nowrap; }
    td a { display: inline-block; padding: 0.25rem 0; }
  `,
})
export class CustomersComponent {
  readonly tiers: KycTier[] = ['none', 'full'];
  readonly name = signal('');
  readonly phone = signal('');
  readonly tier = signal<KycTier | ''>('');
  readonly from = signal('');
  readonly to = signal('');
  private readonly api = inject(CustomersApi);
  readonly list = pagedList<CustomerRow, CustomerFilter>('/admin/customers', (filter, cursor) => this.api.customers(filter, cursor), {
    bad_request: 'customers.error.filter',
    forbidden: 'customers.error.role',
  });

  constructor() {
    if (this.list.page.open()) void this.show();
  }

  set(field: WritableSignal<string>, event: Event): void {
    field.set((event.target as HTMLInputElement).value);
  }

  show(): Promise<void> {
    return this.list.load({
      name: this.name().trim(), phone: this.phone().trim(), kyc_tier: this.tier(), joined_from: this.from(), joined_to: this.to(),
    });
  }
}
