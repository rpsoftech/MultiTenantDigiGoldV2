import { DOCUMENT } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ShopApi } from './shop-api';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

const REVOKE_AFTER_MS = 30_000;
const KEYS = { bad_request: 'shop.error.badRange', too_many_rows: 'shop.error.tooManyRows' };

/** The shop's movements between two days, as a CSV file. */
@Component({
  selector: 'app-transactions',
  imports: [TranslatePipe, ErrorBannerComponent, StaffNavComponent],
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
    </main>
  `,
})
export class TransactionsComponent {
  readonly from = signal('');
  readonly to = signal('');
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
