import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { API_BASE_URL } from '../api/api-client';
import { formatMg, formatPaise } from '../core/money';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { CustomerExtraApi } from './customer-extra-api';
import { CustomerLinksComponent } from './customer-links.component';
import { customerScreen } from './customer-screen';
import { Invoice, Statement } from './types';

const KEYS = {
  bad_request: 'error.invalidDocumentRequest',
  bad_body: 'error.invalidDocumentRequest',
  not_found: 'error.notFoundHere',
  invoice_not_configured: 'error.invoiceNotConfigured',
  not_invoiceable: 'error.notInvoiceable',
  profile_incomplete: 'error.profileIncomplete',
  month_not_ended: 'error.monthNotEnded',
  links_unavailable: 'error.linksUnavailable',
};

/** The customer's GST invoices and monthly statements. Every number shown is the server's. */
@Component({
  selector: 'app-invoices',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, CustomerLinksComponent],
  template: `
    <main class="cs">
      <app-customer-links />
      <h1>{{ 'myInvoices.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />

      <form class="issue-invoice" (submit)="$event.preventDefault(); issueInvoice(transaction())" novalidate>
        <label for="inv-tx">{{ 'myInvoices.transaction' | t }}</label>
        <input id="inv-tx" autocomplete="off" [value]="transaction()" (input)="transaction.set($any($event.target).value)" />
        <button type="submit" [disabled]="page.busy()">{{ 'myInvoices.issue' | t }}</button>
      </form>

      @if (invoices(); as list) {
        @if (!list.length) {
          <p>{{ 'myInvoices.empty' | t }}</p>
        }
        @for (i of list; track i.uuid) {
          <section [attr.data-invoice]="i.uuid">
            <h2><span data-value>{{ i.number }}</span></h2>
            <p>{{ 'myInvoices.kind.' + i.kind | t }} · <time>{{ i.issued_at | date: 'd MMM y' : '+0530' }}</time> ·
              {{ money(i.total_paise) }} · {{ mg(i.quantity_mg) }} · {{ 'metal.' + i.metal | t }}</p>
            <button type="button" class="details" [disabled]="page.busy()" (click)="show(i.uuid)">{{ 'myInvoices.details' | t }}</button>
            <button type="button" class="pdf secondary" (click)="download('invoices', i.uuid)">{{ 'myInvoices.pdf' | t }}</button>
            @if (links()[i.uuid]; as url) {
              <a [href]="url" download>{{ 'myInvoices.open' | t }}</a>
            }
            @if (detail()?.uuid === i.uuid) {
              <dl class="cs-rows">
                <div><dt>{{ 'myInvoices.seller' | t }}</dt><dd data-value>{{ detail()!.seller['name'] }} {{ detail()!.seller['gstin'] }}</dd></div>
                <div><dt>{{ 'myInvoices.buyer' | t }}</dt><dd data-value>{{ detail()!.buyer['name'] }}</dd></div>
                <div><dt>{{ 'myInvoices.taxable' | t }}</dt><dd>{{ money(detail()!.tax.taxable_paise) }}</dd></div>
                <div><dt>{{ 'myInvoices.cgst' | t }}</dt><dd>{{ money(detail()!.tax.cgst_paise) }}</dd></div>
                <div><dt>{{ 'myInvoices.sgst' | t }}</dt><dd>{{ money(detail()!.tax.sgst_paise) }}</dd></div>
                <div><dt>{{ 'myInvoices.igst' | t }}</dt><dd>{{ money(detail()!.tax.igst_paise) }}</dd></div>
              </dl>
            }
          </section>
        }
        @if (cursor()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'common.more' | t }}</button>
        }
      }

      <h2>{{ 'statements.title' | t }}</h2>
      <form class="issue-statement" (submit)="$event.preventDefault(); issueStatement()" novalidate>
        <label for="st-month">{{ 'statements.month' | t }}</label>
        <input id="st-month" type="month" [value]="month()" (input)="month.set($any($event.target).value)" />
        <button type="submit" [disabled]="page.busy()">{{ 'statements.issue' | t }}</button>
      </form>
      @if (statements(); as list) {
        @if (!list.length) {
          <p>{{ 'statements.empty' | t }}</p>
        }
        @for (s of list; track s.uuid) {
          <section [attr.data-statement]="s.uuid">
            <h3><span data-value>{{ s.month }}</span></h3>
            <p>{{ 'metal.gold' | t }}: {{ mg(s.gold.opening_mg) }} → {{ mg(s.gold.closing_mg) }}</p>
            <p>{{ 'metal.silver' | t }}: {{ mg(s.silver.opening_mg) }} → {{ mg(s.silver.closing_mg) }}</p>
            <button type="button" class="details" [disabled]="page.busy()" (click)="lines(s.uuid)">{{ 'statements.lines' | t }}</button>
            <button type="button" class="pdf secondary" (click)="download('statements', s.uuid)">{{ 'myInvoices.pdf' | t }}</button>
            @if (links()[s.uuid]; as url) {
              <a [href]="url" download>{{ 'myInvoices.open' | t }}</a>
            }
            @if (opened()?.uuid === s.uuid) {
              <ul>
                @for (l of opened()!.lines ?? []; track l.line_no) {
                  <li>
                    <time>{{ l.occurred_at | date: 'd MMM y' : '+0530' }}</time>
                    {{ 'statements.type.' + l.type | t }} · {{ 'metal.' + l.metal | t }} · {{ mg(l.quantity_mg) }} ·
                    @if (l.amount_paise) {{{ money(l.amount_paise) }} · }<code data-value>{{ l.transaction_uuid }}</code>
                    @if (l.quantity_mg > 0 && l.type !== 'adjustment') {
                      <button type="button" class="line-invoice" [disabled]="page.busy()" (click)="issueInvoice(l.transaction_uuid)">
                        {{ 'myInvoices.issue' | t }}
                      </button>
                    }
                  </li>
                }
              </ul>
            }
          </section>
        }
      }
    </main>
  `,
})
export class InvoicesComponent {
  readonly invoices = signal<Invoice[] | null>(null);
  readonly cursor = signal<string | null>(null);
  readonly detail = signal<Invoice | null>(null);
  readonly statements = signal<Statement[] | null>(null);
  readonly opened = signal<Statement | null>(null);
  readonly links = signal<Record<string, string>>({});
  readonly transaction = signal('');
  readonly month = signal('');
  readonly page = customerScreen('/invoices');
  readonly mg = formatMg;
  readonly money = formatPaise;
  private readonly api = inject(CustomerExtraApi);
  private readonly base = inject(API_BASE_URL);

  constructor() {
    if (!this.page.open()) return;
    void this.page.attempt(async () => {
      await this.loadInvoices();
      this.statements.set(await this.api.statements());
    }, KEYS);
  }

  private async loadInvoices(): Promise<void> {
    const r = await this.api.invoices();
    this.invoices.set(r.items);
    this.cursor.set(r.next_cursor ?? null);
  }

  async more(): Promise<void> {
    const cursor = this.cursor();
    if (!cursor) return;
    await this.page.change(async () => {
      const r = await this.api.invoices(cursor);
      this.invoices.update((l) => [...(l ?? []), ...r.items]);
      this.cursor.set(r.next_cursor ?? null);
    }, KEYS);
  }

  async issueInvoice(transaction: string): Promise<void> {
    const uuid = transaction.trim();
    if (!uuid) return this.page.error.set('error.invalidDocumentRequest');
    await this.page.change(async () => {
      await this.api.issueInvoice(uuid);
      this.transaction.set('');
      await this.loadInvoices();
    }, KEYS);
  }

  async show(uuid: string): Promise<void> {
    // One at a time, so a slower answer cannot replace a later pick.
    await this.page.change(async () => this.detail.set(await this.api.invoice(uuid)), KEYS);
  }

  async issueStatement(): Promise<void> {
    const month = this.month().trim();
    if (!/^\d{4}-\d{2}$/.test(month)) return this.page.error.set('error.invalidDocumentRequest');
    await this.page.change(async () => {
      await this.api.issueStatement(month);
      this.statements.set(await this.api.statements());
    }, KEYS);
  }

  async lines(uuid: string): Promise<void> {
    await this.page.change(async () => this.opened.set(await this.api.statement(uuid)), KEYS);
  }

  /** A signed link expires, so each press asks for a new one. */
  async download(kind: 'invoices' | 'statements', uuid: string): Promise<void> {
    await this.page.change(async () => {
      const link = await this.api.downloadLink(kind, uuid);
      this.links.update((l) => ({ ...l, [uuid]: this.base + link.url }));
    }, KEYS);
  }
}
