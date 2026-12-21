import { Component, inject, input, OnInit, signal } from '@angular/core';
import { PassbookSection } from '@digigold/config-schema';
import { errorKey } from '../../api/api-error';
import { PassbookEntry } from '../../api/types';
import { VAULT_API } from '../../api/vault-api';
import { formatMg, formatPaise } from '../../core/money';
import { isBrowser } from '../../core/shared';
import { EN } from '../../i18n/en';
import { TranslatePipe } from '../../i18n/translate.pipe';
import { ErrorBannerComponent } from './error-banner.component';

@Component({
  selector: 'app-passbook-section',
  imports: [TranslatePipe, ErrorBannerComponent],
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
                  <td>{{ e.amount_paise === undefined ? '' : money(e.amount_paise) }}</td>
                </tr>
              }
            </tbody>
          </table>
        }
      } @else if (!error()) {
        <p role="status">{{ 'common.loading' | t }}</p>
      }
    </section>
  `,
})
export class PassbookSectionComponent implements OnInit {
  readonly section = input.required<PassbookSection>();
  readonly entries = signal<PassbookEntry[] | null>(null);
  readonly error = signal<string | null>(null);
  readonly mg = formatMg;
  readonly money = formatPaise;
  private readonly api = inject(VAULT_API);
  private readonly browser = isBrowser();

  async ngOnInit(): Promise<void> {
    if (!this.browser) return;
    try {
      this.entries.set(await this.api.passbook());
    } catch (e) {
      this.error.set(errorKey(e));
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
