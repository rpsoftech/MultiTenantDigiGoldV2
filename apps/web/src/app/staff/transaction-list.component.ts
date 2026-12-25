import { DatePipe } from '@angular/common';
import { Component, inject, input, OnInit, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { formatMg, formatPaise } from '../core/money';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { CustomersApi } from './customers-api';
import { ShopTransaction, TransactionFilter, TransactionType } from './customers-types';
import { pagedList } from './paged-list';
import { Metal } from './staff-types';

/** The shop's movements, newest first. With a customer it shows only theirs, without the filters. */
@Component({
  selector: 'app-transaction-list',
  imports: [DatePipe, RouterLink, TranslatePipe, ErrorBannerComponent],
  template: `
    @if (!customer()) {
      <form class="filter" (submit)="$event.preventDefault(); show()" novalidate>
        <label for="list-from">{{ 'txnlist.from' | t }}</label>
        <input id="list-from" type="date" [value]="from()" (input)="from.set($any($event.target).value)" />
        <label for="list-to">{{ 'txnlist.to' | t }}</label>
        <input id="list-to" type="date" [value]="to()" (input)="to.set($any($event.target).value)" />
        <label for="list-type">{{ 'txnlist.type' | t }}</label>
        <select id="list-type" (change)="type.set($any($event.target).value)">
          <option value="">{{ 'txnlist.any' | t }}</option>
          @for (x of types; track x) {
            <option [value]="x">{{ 'metrics.type.' + x | t }}</option>
          }
        </select>
        <label for="list-metal">{{ 'shop.metal' | t }}</label>
        <select id="list-metal" (change)="metal.set($any($event.target).value)">
          <option value="">{{ 'txnlist.any' | t }}</option>
          @for (m of metals; track m) {
            <option [value]="m">{{ 'metal.' + m | t }}</option>
          }
        </select>
        <button type="submit" [disabled]="list.page.busy()">{{ 'shop.show' | t }}</button>
      </form>
    }
    <app-error-banner [messageKey]="list.page.error()" />
    @if (list.items(); as rows) {
      @if (!rows.length) {
        <p>{{ 'txnlist.empty' | t }}</p>
      } @else {
        <div class="scroll" tabindex="0" role="region" [attr.aria-label]="'txnlist.table' | t">
          <table class="cs-table">
            <thead>
              <tr>
                <th scope="col">{{ 'txnlist.when' | t }}</th>
                @if (!customer()) {
                  <th scope="col">{{ 'shopsip.customer' | t }}</th>
                }
                <th scope="col">{{ 'txnlist.type' | t }}</th>
                <th scope="col">{{ 'shop.metal' | t }}</th>
                <th scope="col">{{ 'metrics.quantity' | t }}</th>
                <th scope="col">{{ 'shop.amount' | t }}</th>
                <th scope="col">{{ 'txn.reverse.id' | t }}</th>
              </tr>
            </thead>
            <tbody>
              @for (x of rows; track x.uuid) {
                <tr [attr.data-transaction]="x.uuid">
                  <td><time>{{ x.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></td>
                  @if (!customer()) {
                    <td data-value>
                      <a [routerLink]="['/admin/customers', x.customer.uuid]">{{ x.customer.name || x.customer.phone_masked }}</a>
                    </td>
                  }
                  <td>
                    {{ 'metrics.type.' + x.type | t }}
                    @if (x.reversed) {
                      <strong>{{ 'txnlist.reversed' | t }}</strong>
                    }
                  </td>
                  <td>{{ 'metal.' + x.metal | t }}</td>
                  <td>{{ mg(x.quantity_mg) }}</td>
                  <td>{{ x.amount_paise === undefined ? '' : paise(x.amount_paise) }}</td>
                  <td><code data-value>{{ x.uuid }}</code></td>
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
  `,
  styles: `
    .scroll { overflow-x: auto; } th, td { white-space: nowrap; }
    td a { display: inline-block; padding: 0.25rem 0; }
  `,
})
export class TransactionListComponent implements OnInit {
  /** A customer's public id, or empty for the whole shop. */
  readonly customer = input('');
  readonly types: TransactionType[] = ['buy_online', 'buy_counter', 'sip_buy', 'withdrawal', 'adjustment'];
  readonly metals: Metal[] = ['gold', 'silver'];
  readonly from = signal('');
  readonly to = signal('');
  readonly type = signal<TransactionType | ''>('');
  readonly metal = signal<Metal | ''>('');
  readonly paise = formatPaise;
  readonly mg = formatMg;
  private readonly api = inject(CustomersApi);
  readonly list = pagedList<ShopTransaction, TransactionFilter>(
    '/admin/transactions',
    (filter, cursor) => this.api.transactions(filter, cursor, filter.customer ? 10 : 0),
    { bad_request: 'txnlist.error.filter' },
  );

  /** Asked while the component is made: the check needs that. The list waits for the customer input. */
  private readonly open = this.list.page.open();

  ngOnInit(): void {
    if (this.open) void this.show();
  }

  show(): Promise<void> {
    return this.list.load({ from: this.from(), to: this.to(), type: this.type(), metal: this.metal(), customer: this.customer() });
  }
}
