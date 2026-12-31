import { Component, inject, input, OnInit, signal } from '@angular/core';
import { BalanceSection } from '@digigold/config-schema';
import { ApiError, errorKey } from '../../api/api-error';
import { Balance } from '../../api/types';
import { VAULT_API } from '../../api/vault-api';
import { formatMg } from '../../core/money';
import { isBrowser } from '../../core/shared';
import { TranslatePipe } from '../../i18n/translate.pipe';
import { ErrorBannerComponent } from './error-banner.component';

@Component({
  selector: 'app-balance-section',
  imports: [TranslatePipe, ErrorBannerComponent],
  template: `
    <section [class]="'cs v-' + section().variant" [attr.aria-labelledby]="'bal-h'">
      <h2 id="bal-h">{{ section().props.titleKey | t }}</h2>
      <app-error-banner [messageKey]="error()" />
      @if (balance(); as b) {
        <dl class="cs-rows">
          <div><dt>{{ 'metal.gold' | t }}</dt><dd>{{ mg(b.gold_mg) }}</dd></div>
          <div><dt>{{ 'metal.silver' | t }}</dt><dd>{{ mg(b.silver_mg) }}</dd></div>
        </dl>
      } @else if (!error()) {
        <p role="status">{{ 'common.loading' | t }}</p>
      }
    </section>
  `,
})
export class BalanceSectionComponent implements OnInit {
  readonly section = input.required<BalanceSection>();
  readonly balance = signal<Balance | null>(null);
  readonly error = signal<string | null>(null);
  readonly mg = formatMg;
  private readonly api = inject(VAULT_API);
  private readonly browser = isBrowser();

  async ngOnInit(): Promise<void> {
    if (!this.browser) return;
    try {
      this.balance.set(await this.api.balance());
    } catch (e) {
      this.error.set(errorKey(e as ApiError));
    }
  }
}
