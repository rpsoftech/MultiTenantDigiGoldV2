import { DOCUMENT } from '@angular/common';
import { Component, inject, signal, WritableSignal } from '@angular/core';
import { newKey } from '../core/shared';
import { formatMg } from '../core/money';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ShopApi } from './shop-api';
import { Reversal } from './shop-types';
import { StaffAuthService } from './staff-auth.service';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';
import { TransactionListComponent } from './transaction-list.component';

const REVOKE_AFTER_MS = 30_000;
const KEYS = { bad_request: 'shop.error.badRange', too_many_rows: 'shop.error.tooManyRows' };
const REVERSE_KEYS = {
  not_found: 'txn.reverse.error.notFound',
  already_reversed: 'txn.reverse.error.already',
  insufficient_balance: 'txn.reverse.error.balance',
  not_reversible: 'txn.reverse.error.notReversible',
  reason_required: 'txn.reverse.error.missing',
};

/** The shop's movements as a CSV file and as a list, and for the owner, taking back a wrong credit. */
@Component({
  selector: 'app-transactions',
  imports: [TranslatePipe, ErrorBannerComponent, StaffNavComponent, TransactionListComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'txn.title' | t }}</h1>
      <p>{{ 'txn.intro' | t }}</p>
      <app-error-banner [messageKey]="page.error()" />
      <form (submit)="$event.preventDefault(); download()" novalidate>
        <label for="txn-from">{{ 'txn.from' | t }}</label>
        <input id="txn-from" type="date" [value]="from()" (input)="from.set($any($event.target).value)" />
        <label for="txn-to">{{ 'txn.to' | t }}</label>
        <input id="txn-to" type="date" [value]="to()" (input)="to.set($any($event.target).value)" />
        <button type="submit" [disabled]="page.busy()">{{ 'txn.download' | t }}</button>
      </form>
      @if (owner) {
        <h2>{{ 'txn.reverse.title' | t }}</h2>
        <p>{{ 'txn.reverse.intro' | t }}</p>
        @if (reversed(); as r) {
          <p class="done" role="status">
            {{ 'txn.reverse.done' | t }} <span data-value>{{ mg(r.balance_mg) }}</span> {{ 'metal.' + r.metal | t }}.
            {{ 'txn.reverse.creditNote' | t }}
          </p>
        }
        <form class="reverse" (submit)="$event.preventDefault(); ask()" novalidate>
          <label for="rev-id">{{ 'txn.reverse.id' | t }}</label>
          <input id="rev-id" type="text" [value]="id()" (input)="edit(id, $any($event.target).value)" />
          <label for="rev-reason">{{ 'txn.reverse.reason' | t }}</label>
          <input id="rev-reason" type="text" maxlength="500" [value]="reason()" (input)="edit(reason, $any($event.target).value)" />
          @if (confirming()) {
            <p>{{ 'txn.reverse.warning' | t }}</p>
            <button type="button" class="reverse-yes" [disabled]="page.busy()" (click)="reverse()">{{ 'txn.reverse.confirm' | t }}</button>
            <button type="button" class="secondary" (click)="confirming.set(false)">{{ 'admin.cancel' | t }}</button>
          } @else {
            <button type="submit">{{ 'txn.reverse.button' | t }}</button>
          }
        </form>
      }
      @if (reader) {
        <h2>{{ 'txnlist.title' | t }}</h2>
        <app-transaction-list />
      }
    </main>
  `,
})
export class TransactionsComponent {
  readonly from = signal('');
  readonly to = signal('');
  readonly id = signal('');
  readonly reason = signal('');
  readonly confirming = signal(false);
  readonly reversed = signal<Reversal | null>(null);
  readonly mg = formatMg;
  private readonly role = inject(StaffAuthService).role();
  readonly owner = this.role === 'owner';
  /** Who may read the list; the server decides it again. */
  readonly reader = this.role === 'owner' || this.role === 'accountant';
  /** Kept until the request is answered, so trying again after a lost answer reverses once. */
  private key: string | null = null;
  private readonly api = inject(ShopApi);
  private readonly document = inject(DOCUMENT);
  readonly page = staffPage('/admin/transactions');

  constructor() {
    this.page.open();
  }

  async download(): Promise<void> {
    const from = this.from();
    const to = this.to();
    if (!from || !to) return this.page.error.set('shop.error.badRange');
    await this.page.change(async () => this.save(`transactions-${from}-to-${to}.csv`, await this.api.transactionsCsv(from, to)), KEYS);
  }

  /** A changed field is a new request. */
  edit(field: WritableSignal<string>, value: string): void {
    field.set(value);
    this.key = null;
    this.confirming.set(false);
    this.reversed.set(null);
  }

  ask(): void {
    const filled = this.id().trim() !== '' && this.reason().trim() !== '';
    this.page.error.set(filled ? null : 'txn.reverse.error.missing');
    this.confirming.set(filled);
  }

  async reverse(): Promise<void> {
    await this.page.change(async () => {
      this.key ??= newKey();
      const done = await this.api.reverseTransaction(this.id().trim(), this.reason().trim(), this.key);
      this.key = null;
      this.id.set('');
      this.reason.set('');
      this.confirming.set(false);
      this.reversed.set(done);
    }, REVERSE_KEYS);
  }

  /** The route needs the staff token, so a plain link cannot fetch it: the file is handed to the browser from here. */
  private save(name: string, csv: string): void {
    const url = URL.createObjectURL(new Blob([csv], { type: 'text/csv;charset=utf-8' }));
    const a = this.document.createElement('a');
    a.href = url;
    a.download = name;
    // Some browsers only follow a link that is on the page, and read the file after the click has returned.
    this.document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), REVOKE_AFTER_MS);
  }
}
