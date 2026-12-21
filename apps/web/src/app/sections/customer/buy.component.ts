import { Component, computed, inject, input, OnInit, signal } from '@angular/core';
import { BuySection } from '@digigold/config-schema';
import { ApiClient } from '../../api/api-client';
import { ApiError, errorKey } from '../../api/api-error';
import { Balance, Metal, Quote, Rate } from '../../api/types';
import { VAULT_API } from '../../api/vault-api';
import { formatMg, formatPaise, rupeesToPaise } from '../../core/money';
import { isBrowser, newKey } from '../../core/shared';
import { TranslatePipe } from '../../i18n/translate.pipe';
import { CountdownComponent } from './countdown.component';
import { ErrorBannerComponent } from './error-banner.component';

/**
 * Buy flow. The server prices everything: the screen asks for a quote, shows the server's numbers
 * and the lock countdown, and confirms that exact quote. Nothing here multiplies, rounds or sums a price.
 */
@Component({
  selector: 'app-buy-section',
  imports: [TranslatePipe, CountdownComponent, ErrorBannerComponent],
  template: `
    <section [class]="'cs v-' + section().variant" aria-labelledby="buy-h">
      <h2 id="buy-h">{{ section().props.titleKey | t }}</h2>

      @if (pausedKey(); as paused) {
        <p class="cs-error" role="alert">{{ paused | t }}</p>
      } @else if (rate(); as r) {
        <p class="cs-rate">
          {{ 'buy.liveRate' | t }}: <strong>{{ money(r.final_rate_paise_g ?? 0) }}</strong> {{ 'buy.perGram' | t }}
          <small>{{ 'buy.displayOnly' | t }}</small>
        </p>
      }

      @if (!quote()) {
        <form (submit)="$event.preventDefault(); getQuote()" novalidate>
          <label for="buy-metal">{{ 'buy.metal' | t }}</label>
          <select id="buy-metal" [value]="metal()" (change)="setMetal($any($event.target).value)">
            @for (m of section().props.metals; track m) {
              <option [value]="m">{{ 'metal.' + m | t }}</option>
            }
          </select>
          <label for="buy-amount">{{ 'buy.amount' | t }}</label>
          <input id="buy-amount" inputmode="decimal" autocomplete="off" [value]="amountText()"
            (input)="amountText.set($any($event.target).value)" [attr.aria-invalid]="formError() ? 'true' : null" aria-describedby="buy-err" />
          <div id="buy-err"><app-error-banner [messageKey]="pausedKey() ? null : formError()" /></div>
          <button type="submit" [disabled]="busy() || !!pausedKey()">{{ 'buy.getPrice' | t }}</button>
        </form>
      } @else {
        @if (quote(); as q) {
          <dl class="cs-rows" aria-label="{{ 'buy.quoteDetails' | t }}">
            <div><dt>{{ 'buy.rate' | t }}</dt><dd>{{ money(q.final_rate_paise_g) }}</dd></div>
            <div><dt>{{ 'buy.gst' | t }}</dt><dd>{{ money(q.gst_paise_g) }}</dd></div>
            <div><dt>{{ 'buy.quantity' | t }}</dt><dd>{{ mg(q.quantity_mg) }}</dd></div>
            <div><dt>{{ 'buy.total' | t }}</dt><dd>{{ money(q.amount_paise) }}</dd></div>
          </dl>
          @if (!expired()) {
            @for (k of [q.uuid]; track k) {
              <app-countdown [durationMs]="ttlMs()" labelKey="buy.lockEnds" (expired)="onExpired()" />
            }
          }
        }
        <app-error-banner [messageKey]="expired() ? 'error.quoteExpired' : error()" />
        @if (done()) {
          <p role="status">{{ 'buy.done' | t }} <strong>{{ mg(doneBalance()!) }}</strong></p>
          <button type="button" (click)="reset()">{{ 'buy.again' | t }}</button>
        } @else {
          <button type="button" (click)="confirm()" [disabled]="busy() || expired()">{{ 'buy.confirm' | t }}</button>
          <button type="button" class="secondary" (click)="reset()">{{ (expired() ? 'buy.newPrice' : 'common.cancel') | t }}</button>
        }
      }
    </section>
  `,
})
export class BuySectionComponent implements OnInit {
  readonly section = input.required<BuySection>();
  readonly money = formatPaise;
  readonly mg = formatMg;

  readonly metal = signal<Metal>('gold');
  readonly amountText = signal('');
  readonly rates = signal<Rate[]>([]);
  readonly quote = signal<Quote | null>(null);
  readonly expired = signal(false);
  readonly busy = signal(false);
  readonly formError = signal<string | null>(null);
  readonly error = signal<string | null>(null);
  readonly done = signal(false);
  readonly doneBalance = signal<number | null>(null);
  private key = newKey();

  readonly rate = computed(() => this.rates().find((r) => r.metal === this.metal() && r.available) ?? null);
  /** Why this metal cannot be priced right now, as the server said: a closed market and a paused rate read differently. */
  readonly pausedKey = computed(() => {
    const r = this.rates().find((x) => x.metal === this.metal() && !x.available);
    if (!r) return null;
    return r.reason === 'market_closed' ? 'error.marketClosed' : 'error.ratesPaused';
  });
  /** Lock length as the server stamped it: both times are from the server, so client clock drift cannot matter. */
  readonly ttlMs = computed(() => {
    const q = this.quote();
    return q ? Math.max(0, Date.parse(q.expires_at) - Date.parse(q.created_at)) : 0;
  });

  private readonly api = inject(ApiClient);
  private readonly vault = inject(VAULT_API);
  private readonly browser = isBrowser();

  async ngOnInit(): Promise<void> {
    if (!this.browser) return;
    this.metal.set(this.section().props.metals[0] ?? 'gold');
    try {
      this.rates.set(await this.api.rates());
    } catch (e) {
      this.formError.set(errorKey(e));
    }
  }

  setMetal(m: Metal): void {
    this.metal.set(m);
  }

  async getQuote(): Promise<void> {
    if (this.busy()) return;
    this.formError.set(null);
    const paise = rupeesToPaise(this.amountText());
    if (paise === null) return this.formError.set('error.invalidAmount');
    this.busy.set(true);
    try {
      const q = await this.api.createQuote({ metal: this.metal(), amount_paise: paise });
      this.quote.set(q);
      this.expired.set(q.expired);
      this.error.set(null);
      this.key = newKey();
    } catch (e) {
      this.formError.set(errorKey(e));
      if (e instanceof ApiError && e.code === 'market_closed') this.refreshRates();
    } finally {
      this.busy.set(false);
    }
  }

  onExpired(): void {
    this.expired.set(true);
  }

  async confirm(): Promise<void> {
    const q = this.quote();
    if (!q || this.expired() || this.busy()) return;
    this.busy.set(true);
    this.error.set(null);
    try {
      const r = await this.vault.purchase(q, this.key);
      this.doneBalance.set(q.metal === 'gold' ? (r.balance as Balance).gold_mg : (r.balance as Balance).silver_mg);
      this.done.set(true);
    } catch (e) {
      if (e instanceof ApiError && (e.code === 'quote_expired' || e.status === 410)) this.expired.set(true);
      else this.error.set(errorKey(e));
    } finally {
      this.busy.set(false);
    }
  }

  reset(): void {
    this.quote.set(null);
    this.expired.set(false);
    this.error.set(null);
    this.done.set(false);
    this.key = newKey();
  }

  private async refreshRates(): Promise<void> {
    try {
      this.rates.set(await this.api.rates());
    } catch {
      /* keep the error already shown */
    }
  }
}
