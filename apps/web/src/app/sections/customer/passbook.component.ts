import { Component, inject, input, OnInit, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { PassbookSection } from '@digigold/config-schema';
import { ApiError, errorKey } from '../../api/api-error';
import { PassbookEntry } from '../../api/types';
import { VAULT_API } from '../../api/vault-api';
import { formatMg, formatPaise } from '../../core/money';
import { isBrowser } from '../../core/shared';
import { CustomerExtraApi } from '../../customer-extra/customer-extra-api';
import { EN } from '../../i18n/en';
import { TranslatePipe } from '../../i18n/translate.pipe';
import { ErrorBannerComponent } from './error-banner.component';

/** The api's page size: a full page means there may be older entries. */
const PAGE = 50;

const INVOICE_KEYS: Record<string, string> = {
  not_invoiceable: 'error.notInvoiceable',
  invoice_not_configured: 'error.invoiceNotConfigured',
  profile_incomplete: 'error.profileIncomplete',
};

@Component({
  selector: 'app-passbook-section',
  imports: [RouterLink, TranslatePipe, ErrorBannerComponent],
  template: `
    <section [class]="'cs v-' + section().variant" aria-labelledby="pb-h">
      <h2 id="pb-h">{{ section().props.titleKey | t }}</h2>
      <app-error-banner [messageKey]="error()" />
      @if (entries(); as list) {
        @if (list.length === 0) {
          <p>{{ 'passbook.empty' | t }}</p>
        } @else {
          <table class="cs-table">
            <thead>
              <tr>
                <th scope="col">{{ 'passbook.date' | t }}</th>
                <th scope="col">{{ 'passbook.kind' | t }}</th>
                <th scope="col">{{ 'passbook.metal' | t }}</th>
                <th scope="col">{{ 'passbook.quantity' | t }}</th>
                <th scope="col">{{ 'passbook.amount' | t }}</th>
              </tr>
            </thead>
            <tbody>
              @for (e of list; track e.uuid) {
                <tr>
                  <td><time [attr.datetime]="e.created_at">{{ day(e.created_at) }}</time></td>
                  <td>{{ kindKey(e.kind) | t }}</td>
                  <td>{{ 'metal.' + e.metal | t }}</td>
                  <td>{{ mg(e.quantity_mg) }}</td>
                  <td>{{ e.amount_paise ? money(e.amount_paise) : '' }}</td>
                </tr>
                <!-- A row of its own: a button inside a column makes the table too wide for a phone. -->
                @if (e.transaction_uuid; as tx) {
                  <tr>
                    <td colspan="5">
                      @if (invoices()[tx]; as number) {
                        {{ 'myInvoices.kind.invoice' | t }} <a routerLink="/invoices" data-value>{{ number }}</a>
                      } @else {
                        <button type="button" class="get-invoice" [disabled]="invoicing()" (click)="invoice(tx)">
                          {{ 'myInvoices.issue' | t }}
                        </button>
                      }
                      @if (refused()?.transaction === tx) {
                        <span role="alert">{{ refused()!.key | t }}</span>
                      }
                    </td>
                  </tr>
                }
              }
            </tbody>
          </table>
          @if (more()) {
            <button type="button" (click)="older()" [disabled]="busy()">{{ 'passbook.more' | t }}</button>
          }
        }
      } @else if (!error()) {
        <p role="status">{{ 'common.loading' | t }}</p>
      }
    </section>
  `,
  // Five columns are tight on a phone: with the usual cell padding the page scrolls sideways at 360px.
  styles: `@media (max-width: 30rem) { .cs-table th, .cs-table td { padding-inline: 0.25rem; } }`,
})
export class PassbookSectionComponent implements OnInit {
  readonly section = input.required<PassbookSection>();
  readonly entries = signal<PassbookEntry[] | null>(null);
  readonly error = signal<string | null>(null);
  readonly more = signal(false);
  readonly busy = signal(false);
  readonly invoicing = signal(false);
  /** Invoice numbers already asked for, by transaction uuid. */
  readonly invoices = signal<Record<string, string>>({});
  readonly mg = formatMg;
  readonly money = formatPaise;
  /** Why the last invoice was not made. It shows in its own row, which may be far below the top. */
  readonly refused = signal<{ transaction: string; key: string } | null>(null);
  private readonly api = inject(VAULT_API);
  private readonly documents = inject(CustomerExtraApi);
  private readonly browser = isBrowser();

  async ngOnInit(): Promise<void> {
    if (!this.browser) return;
    try {
      const page = await this.api.passbook();
      this.entries.set(page);
      this.more.set(page.length >= PAGE);
    } catch (e) {
      this.error.set(errorKey(e));
    }
  }

  async older(): Promise<void> {
    const last = this.entries()?.at(-1);
    if (!last || this.busy()) return;
    this.busy.set(true);
    this.error.set(null);
    try {
      const page = await this.api.passbook(last.uuid);
      this.entries.update((l) => [...(l ?? []), ...page]);
      this.more.set(page.length >= PAGE);
    } catch (e) {
      this.error.set(errorKey(e));
    } finally {
      this.busy.set(false);
    }
  }

  /** The server makes the invoice the first time and returns the same one after that. */
  async invoice(transaction: string): Promise<void> {
    if (this.invoicing()) return;
    this.invoicing.set(true);
    this.refused.set(null);
    try {
      const { number } = await this.documents.issueInvoice(transaction);
      this.invoices.update((all) => ({ ...all, [transaction]: number }));
    } catch (e) {
      this.refused.set({ transaction, key: (e instanceof ApiError && INVOICE_KEYS[e.code]) || errorKey(e) });
    } finally {
      this.invoicing.set(false);
    }
  }

  /** Unknown kinds from a newer server show a neutral label instead of a raw code. */
  kindKey(kind: string): string {
    const key = `passbook.kind.${kind}`;
    return key in EN ? key : 'passbook.kind.other';
  }

  /** The calendar day of a UTC timestamp, in IST as the product shows to customers. */
  day(iso: string): string {
    return new Date(iso).toLocaleDateString('en-IN', { timeZone: 'Asia/Kolkata', day: '2-digit', month: 'short', year: 'numeric' });
  }
}
