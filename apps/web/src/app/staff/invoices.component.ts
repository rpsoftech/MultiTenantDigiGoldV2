import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { ApiError } from '../api/api-error';
import { formatMg, formatPaise } from '../core/money';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { InvoicesApi } from './invoices-api';
import { DownloadLink, Invoice } from './invoices-types';
import { onlyCurrent } from './only-current';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

const KEYS = { not_reversed: 'invoices.error.notReversed', not_found: 'error.alreadyGone', links_unavailable: 'invoices.error.links' };

/** Every invoice and credit note of the shop, one of them in full, its PDF link, and cancelling a reversed sale. */
@Component({
  selector: 'app-invoices',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'invoices.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (issued(); as number) {
        <p role="status" class="issued">{{ 'invoices.creditNoteIssued' | t }} <span data-value>{{ number }}</span></p>
      }
      @if (open(); as i) {
        <section class="detail">
          <h2 data-value>{{ i.number }}</h2>
          <dl>
            <dt>{{ 'invoices.kind' | t }}</dt>
            <dd>{{ 'invoices.kind.' + i.kind | t }}</dd>
            @if (i.original_number) {
              <dt>{{ 'invoices.original' | t }}</dt>
              <dd data-value>{{ i.original_number }}</dd>
            }
            <dt>{{ 'invoices.issued' | t }}</dt>
            <dd><time>{{ i.issued_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></dd>
            <dt>{{ 'invoices.supplied' | t }}</dt>
            <dd><time>{{ i.supply_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></dd>
            <dt>{{ 'invoices.transaction' | t }}</dt>
            <dd data-value>{{ i.transaction_uuid }}</dd>
            <dt>{{ 'invoices.seller' | t }}</dt>
            <dd data-value>{{ i.seller.name }} {{ i.seller.gstin }} {{ i.seller.address }}</dd>
            @if (i.seller.state_code) {
              <dt>{{ 'invoices.stateCode' | t }}</dt>
              <dd data-value>{{ i.seller.state_code }}</dd>
            }
            <dt>{{ 'invoices.buyer' | t }}</dt>
            <dd data-value>{{ i.buyer.name }} {{ i.buyer.address }}</dd>
            <dt>{{ 'invoices.metal' | t }}</dt>
            <dd>{{ 'metal.' + i.metal | t }}</dd>
            <dt>{{ 'invoices.hsn' | t }}</dt>
            <dd data-value>{{ i.hsn_code }}</dd>
            <dt>{{ 'invoices.quantity' | t }}</dt>
            <dd>{{ mg(i.quantity_mg) }}</dd>
            <dt>{{ 'invoices.rate' | t }}</dt>
            <dd>{{ paise(i.rate_paise_g) }}</dd>
            <dt>{{ 'invoices.gross' | t }}</dt>
            <dd>{{ paise(i.gross_paise) }}</dd>
            <dt>{{ 'invoices.discount' | t }}</dt>
            <dd>{{ paise(i.discount_paise) }}</dd>
            <dt>{{ 'invoices.gstRate' | t }}</dt>
            <dd>{{ percent(i.tax.gst_bps) }}</dd>
            <dt>{{ 'invoices.taxable' | t }}</dt>
            <dd>{{ paise(i.tax.taxable_paise) }}</dd>
            <dt>{{ 'invoices.cgst' | t }}</dt>
            <dd>{{ paise(i.tax.cgst_paise) }}</dd>
            <dt>{{ 'invoices.sgst' | t }}</dt>
            <dd>{{ paise(i.tax.sgst_paise) }}</dd>
            <dt>{{ 'invoices.igst' | t }}</dt>
            <dd>{{ paise(i.tax.igst_paise) }}</dd>
            <dt>{{ 'invoices.total' | t }}</dt>
            <dd>{{ paise(i.total_paise) }}</dd>
          </dl>
          <button type="button" class="link" [disabled]="page.busy()" (click)="getLink(i)">{{ 'invoices.getLink' | t }}</button>
          @if (link(); as l) {
            <p>
              <a class="pdf" [href]="l.url">{{ 'invoices.download' | t }}</a> · {{ 'invoices.linkEnds' | t }}
              <time>{{ l.expires_at | date: 'd MMM y, HH:mm' : '+0530' }}</time>
            </p>
          }
          @if (i.kind === 'invoice') {
            @if (confirming()) {
              <p>{{ 'invoices.creditNoteHelp' | t }}</p>
              <button type="button" class="credit-yes" [disabled]="page.busy()" (click)="creditNote(i)">
                {{ 'invoices.creditNoteConfirm' | t }}
              </button>
              <button type="button" class="secondary" (click)="confirming.set(false)">{{ 'admin.cancel' | t }}</button>
            } @else {
              <button type="button" class="secondary credit" (click)="confirming.set(true)">{{ 'invoices.creditNote' | t }}</button>
            }
          }
          <button type="button" class="secondary close" (click)="close()">{{ 'invoices.close' | t }}</button>
        </section>
      }
      @if (items(); as all) {
        @if (!all.length) {
          <p>{{ 'invoices.empty' | t }}</p>
        } @else {
          <table>
            <thead>
              <tr>
                <th>{{ 'invoices.number' | t }}</th>
                <th>{{ 'invoices.kind' | t }}</th>
                <th>{{ 'invoices.issued' | t }}</th>
                <th>{{ 'invoices.buyer' | t }}</th>
                <th>{{ 'invoices.total' | t }}</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              @for (i of all; track i.uuid) {
                <tr [attr.data-invoice]="i.uuid">
                  <td data-value>{{ i.number }}</td>
                  <td>{{ 'invoices.kind.' + i.kind | t }}</td>
                  <td><time>{{ i.issued_at | date: 'd MMM y' : '+0530' }}</time></td>
                  <td data-value>{{ i.buyer.name }}</td>
                  <td>{{ paise(i.total_paise) }}</td>
                  <td><button type="button" class="view" (click)="view(i.uuid)">{{ 'invoices.view' | t }}</button></td>
                </tr>
              }
            </tbody>
          </table>
        }
        @if (next()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'invoices.more' | t }}</button>
        }
      }
    </main>
  `,
  styles: `table { display: block; overflow-x: auto; } th, td { padding: 0.25rem 0.5rem; text-align: left; }`,
})
export class InvoicesComponent {
  readonly paise = formatPaise;
  readonly mg = formatMg;
  /** Basis points as a percent: 300 is "3%", 25 is "0.25%". */
  readonly percent = (bps: number) => `${bps / 100}%`;
  readonly items = signal<Invoice[] | null>(null);
  /** Number of the credit note just issued. */
  readonly issued = signal('');
  readonly next = signal('');
  readonly open = signal<Invoice | null>(null);
  readonly link = signal<DownloadLink | null>(null);
  readonly confirming = signal(false);
  private readonly api = inject(InvoicesApi);
  readonly page = staffPage('/admin/invoices');
  /** Counts what was asked to be shown, so a late answer for an earlier invoice is dropped. */
  private shown = 0;

  constructor() {
    if (this.page.open()) void this.load();
  }

  async view(uuid: string): Promise<void> {
    const asked = ++this.shown;
    const current = () => asked === this.shown;
    this.issued.set('');
    await this.page.attempt(() => onlyCurrent(current, async () => {
      const i = await this.api.invoice(uuid);
      if (current()) this.show(i);
    }), KEYS);
  }

  close(): void {
    this.shown++;
    this.issued.set('');
    this.show(null);
  }

  async getLink(i: Invoice): Promise<void> {
    const asked = this.shown;
    const current = () => asked === this.shown;
    await this.page.change(() => onlyCurrent(current, async () => {
      const l = await this.api.downloadLink(i.uuid);
      if (current()) this.link.set(l);
    }), KEYS);
  }

  async creditNote(i: Invoice): Promise<void> {
    const asked = this.shown;
    await this.page.change(async () => {
      this.issued.set('');
      const note = await this.api.creditNote(i.uuid);
      this.issued.set(note.number);
      // Whoever opened another invoice or closed this one meanwhile keeps what they chose.
      if (asked === this.shown) {
        this.shown++;
        this.show(note);
      }
      // The note exists from here on: a failed refresh must not read as a failed credit note.
      try {
        await this.fetch();
      } catch (e) {
        if (e instanceof ApiError && e.status === 401) throw e;
        this.page.error.set('invoices.error.listStale');
      }
    }, KEYS);
  }

  async more(): Promise<void> {
    await this.page.change(async () => {
      const p = await this.api.invoices(this.next());
      this.items.update((all) => [...(all ?? []), ...p.items]);
      this.next.set(p.next_cursor ?? '');
    });
  }

  private show(i: Invoice | null): void {
    this.open.set(i);
    this.link.set(null);
    this.confirming.set(false);
  }

  private load(): Promise<void> {
    return this.page.attempt(() => this.fetch());
  }

  private async fetch(): Promise<void> {
    const p = await this.api.invoices();
    this.items.set(p.items);
    this.next.set(p.next_cursor ?? '');
  }
}
