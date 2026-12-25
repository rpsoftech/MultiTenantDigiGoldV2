import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { formatMg, formatPaise } from '../core/money';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { InvoicesApi } from './invoices-api';
import { Report } from './invoices-types';
import { onlyCurrent } from './only-current';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

const KEYS = { not_found: 'error.alreadyGone', bad_request: 'reconciliation.error.date' };

/** The daily comparison of gateway, ledger and vendor orders. Read only. */
@Component({
  selector: 'app-reconciliation',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'reconciliation.title' | t }}</h1>
      <form (submit)="$event.preventDefault(); load()" novalidate>
        <label for="rec-from">{{ 'reconciliation.from' | t }}</label>
        <input id="rec-from" type="date" [value]="from()" (input)="from.set($any($event.target).value)" />
        <label for="rec-to">{{ 'reconciliation.to' | t }}</label>
        <input id="rec-to" type="date" [value]="to()" (input)="to.set($any($event.target).value)" />
        <button type="submit" [disabled]="loading()">{{ 'reconciliation.show' | t }}</button>
      </form>
      <app-error-banner [messageKey]="page.error()" />
      @if (open(); as r) {
        <section class="detail">
          <h2><time>{{ r.business_date }}</time> · {{ 'reconciliation.version' | t }} {{ r.version }}</h2>
          <dl>
            <dt>{{ 'reconciliation.status' | t }}</dt>
            <dd>{{ 'reconciliation.status.' + r.status | t }}</dd>
            <dt>{{ 'reconciliation.gatewayCheck' | t }}</dt>
            <dd>{{ 'reconciliation.check.' + r.gateway_check | t }}</dd>
            <dt>{{ 'reconciliation.vendorCheck' | t }}</dt>
            <dd>{{ 'reconciliation.check.' + r.vendor_check | t }}</dd>
            @if (r.provider) {
              <dt>{{ 'reconciliation.provider' | t }}</dt>
              <dd data-value>{{ r.provider }}</dd>
            }
            @if (r.failure_code) {
              <dt>{{ 'reconciliation.failure' | t }}</dt>
              <dd data-value>{{ r.failure_code }}</dd>
            }
            <dt>{{ 'reconciliation.generated' | t }}</dt>
            <dd><time>{{ r.generated_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></dd>
            <dt>{{ 'reconciliation.gatewayPayments' | t }}</dt>
            <dd>{{ r.summary.gateway_payments }}</dd>
            <dt>{{ 'reconciliation.recordedPayments' | t }}</dt>
            <dd>{{ r.summary.recorded_payments }}</dd>
            <dt>{{ 'reconciliation.ledgerCredits' | t }}</dt>
            <dd>{{ r.summary.ledger_credits }}</dd>
            <dt>{{ 'reconciliation.captured' | t }}</dt>
            <dd>{{ paise(r.summary.gateway_captured_paise) }}</dd>
            <dt>{{ 'reconciliation.credited' | t }}</dt>
            <dd>{{ paise(r.summary.ledger_credited_paise) }}</dd>
            <dt>{{ 'reconciliation.gold' | t }}</dt>
            <dd>{{ mg(r.summary.ledger_credited_gold_mg) }}</dd>
            <dt>{{ 'reconciliation.silver' | t }}</dt>
            <dd>{{ mg(r.summary.ledger_credited_silver_mg) }}</dd>
          </dl>
          <h3>{{ 'reconciliation.findings' | t }}</h3>
          @if (!r.findings?.length) {
            <p>{{ 'reconciliation.noFindings' | t }}</p>
          } @else {
            <table class="findings" tabindex="0">
              <thead>
                <tr>
                  <th>{{ 'reconciliation.finding' | t }}</th>
                  <th>{{ 'reconciliation.severity' | t }}</th>
                  <th>{{ 'reconciliation.ids' | t }}</th>
                  <th>{{ 'reconciliation.expected' | t }}</th>
                  <th>{{ 'reconciliation.actual' | t }}</th>
                </tr>
              </thead>
              <tbody>
                @for (f of r.findings; track f.uuid) {
                  <tr>
                    <td>{{ 'reconciliation.type.' + f.type | t }} @if (f.metal) { · {{ 'metal.' + f.metal | t }} }</td>
                    <td>{{ 'reconciliation.severity.' + f.severity | t }}</td>
                    <td data-value>
                      {{ f.provider }} {{ f.provider_payment_id }}
                      @for (id of [f.purchase_uuid, f.payment_uuid, f.transaction_uuid]; track $index) {
                        @if (id) {
                          <br />{{ id }}
                        }
                      }
                    </td>
                    <td>{{ amount(f.expected_paise, f.expected_mg) }}</td>
                    <td>{{ amount(f.actual_paise, f.actual_mg) }}</td>
                  </tr>
                }
              </tbody>
            </table>
          }
          <button type="button" class="secondary close" (click)="close()">{{ 'invoices.close' | t }}</button>
        </section>
      }
      @if (versions(); as v) {
        <section class="versions">
          <h2>{{ 'reconciliation.versionsOf' | t }} <time>{{ v.date }}</time></h2>
          @if (!v.items.length) {
            <p>{{ 'reconciliation.empty' | t }}</p>
          }
          <ul>
            @for (r of v.items; track r.uuid) {
              <li>
                {{ 'reconciliation.version' | t }} {{ r.version }} · {{ 'reconciliation.status.' + r.status | t }} ·
                <time>{{ r.generated_at | date: 'd MMM y, HH:mm' : '+0530' }}</time>
                @if (r.is_current) {
                  · {{ 'reconciliation.current' | t }}
                }
                <button type="button" class="view" (click)="view(r.uuid)">{{ 'invoices.view' | t }}</button>
              </li>
            }
          </ul>
        </section>
      }
      @if (items(); as all) {
        @if (!all.length) {
          <p>{{ 'reconciliation.empty' | t }}</p>
        } @else {
          <table class="reports">
            <thead>
              <tr>
                <th>{{ 'reconciliation.day' | t }}</th>
                <th>{{ 'reconciliation.version' | t }}</th>
                <th>{{ 'reconciliation.status' | t }}</th>
                <th>{{ 'reconciliation.findings' | t }}</th>
                <th>{{ 'reconciliation.critical' | t }}</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              @for (r of all; track r.uuid) {
                <tr [attr.data-report]="r.uuid">
                  <td><time>{{ r.business_date }}</time></td>
                  <td>{{ r.version }}</td>
                  <td>{{ 'reconciliation.status.' + r.status | t }}</td>
                  <td>{{ r.summary.finding_count }}</td>
                  <td>{{ r.summary.critical_count }}</td>
                  <td>
                    <button type="button" class="view" (click)="view(r.uuid)">{{ 'invoices.view' | t }}</button>
                    <button type="button" class="secondary history" (click)="history(r.business_date)">
                      {{ 'reconciliation.history' | t }}
                    </button>
                  </td>
                </tr>
              }
            </tbody>
          </table>
        }
      }
    </main>
  `,
  styles: `table { display: block; overflow-x: auto; } th, td { padding: 0.25rem 0.5rem; text-align: left; vertical-align: top; }`,
})
export class ReconciliationComponent {
  readonly paise = formatPaise;
  readonly mg = formatMg;
  /** Empty means the server's own range, the latest days. */
  readonly from = signal('');
  readonly to = signal('');
  readonly items = signal<Report[] | null>(null);
  readonly open = signal<Report | null>(null);
  readonly versions = signal<{ date: string; items: Report[] } | null>(null);
  readonly loading = signal(false);
  private readonly api = inject(InvoicesApi);
  readonly page = staffPage('/admin/reconciliation');
  private listed = 0;
  private shown = 0;
  private asked = 0;

  constructor() {
    if (this.page.open()) void this.load();
  }

  /** A finding compares money or metal, never both. */
  amount(paise: number | undefined, mg: number | undefined): string {
    return paise !== undefined ? formatPaise(paise) : mg !== undefined ? formatMg(mg) : '–';
  }

  async load(): Promise<void> {
    const n = ++this.listed;
    const current = () => n === this.listed;
    this.loading.set(true);
    await this.page.attempt(() => onlyCurrent(current, async () => {
      const items = await this.api.reports(this.from(), this.to());
      if (current()) this.items.set(items);
    }), KEYS);
    if (current()) this.loading.set(false);
  }

  view(uuid: string): Promise<void> {
    const n = ++this.shown;
    const current = () => n === this.shown;
    return this.page.attempt(() => onlyCurrent(current, async () => {
      const r = await this.api.report(uuid);
      if (current()) this.open.set(r);
    }), KEYS);
  }

  close(): void {
    this.shown++;
    this.open.set(null);
  }

  history(date: string): Promise<void> {
    const n = ++this.asked;
    const current = () => n === this.asked;
    return this.page.attempt(() => onlyCurrent(current, async () => {
      const items = await this.api.versions(date);
      if (current()) this.versions.set({ date, items });
    }), KEYS);
  }
}
