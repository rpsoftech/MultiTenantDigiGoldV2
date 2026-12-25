import { DOCUMENT } from '@angular/common';
import { Component, computed, DestroyRef, inject, input, OnInit, signal } from '@angular/core';
import { BuySection } from '@digigold/config-schema';
import { ApiClient } from '../../api/api-client';
import { ApiError, errorKey } from '../../api/api-error';
import { Metal, PaymentProof, Purchase, Quote, Rate } from '../../api/types';
import { VAULT_API } from '../../api/vault-api';
import { CHECKOUTS, CheckoutResult } from '../../checkout/payment-checkout';
import { NOW } from '../../core/clock';
import { formatMg, formatPaise, rupeesToPaise } from '../../core/money';
import { Poller } from '../../core/poller';
import { isBrowser, newKey } from '../../core/shared';
import { TranslatePipe } from '../../i18n/translate.pipe';
import { CountdownComponent } from './countdown.component';
import { ErrorBannerComponent } from './error-banner.component';

/**
 * Buy flow. The server prices everything: the screen asks for a quote, shows the server's numbers and the lock
 * countdown, then starts a purchase (the server locks its own price again) and hands the server's gateway order to the
 * shop's checkout. Only the server says whether a payment counted. Nothing here multiplies, rounds or sums a price.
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
          {{ (old() ? 'buy.oldRate' : 'buy.liveRate') | t }}: <strong>{{ money(r.final_rate_paise_g ?? 0) }}</strong> {{ 'buy.perGram' | t }}
          <small>{{ 'buy.displayOnly' | t }}</small>
        </p>
        @if (old()) {
          <p class="cs-error" role="status">{{ 'buy.oldRateNote' | t }}</p>
        }
      }
      <app-error-banner [messageKey]="loadError()" />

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
      } @else if (quote(); as q) {
        @if (purchase(); as p) {
          <dl class="cs-rows" aria-label="{{ 'buy.quoteDetails' | t }}">
            <div><dt>{{ 'buy.rate' | t }}</dt><dd>{{ money(p.rate_paise_g) }}</dd></div>
            <div><dt>{{ 'buy.quantity' | t }}</dt><dd>{{ mg(p.quantity_mg) }}</dd></div>
            <div><dt>{{ 'buy.total' | t }}</dt><dd>{{ money(p.amount_paise) }}</dd></div>
          </dl>
          @if (!expired() && !settled() && !proof()) {
            @for (k of [p.uuid]; track k) {
              <app-countdown [durationMs]="lockMs()" labelKey="buy.lockEnds" (expired)="onExpired()" />
            }
          }
        } @else {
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
        <app-error-banner [messageKey]="banner()" />
        @if (settled(); as state) {
          @if (state === 'paid') {
            <p role="status">
              {{ 'buy.paid' | t }}
              @if (doneBalance() !== null) {
                {{ 'buy.done' | t }} <strong>{{ mg(doneBalance()!) }}</strong>
              }
            </p>
          } @else {
            <p class="cs-error" role="alert">{{ 'buy.state.' + state | t }}</p>
          }
          <button type="button" (click)="reset()">{{ 'buy.again' | t }}</button>
        } @else if (proof()) {
          @if (!rejected()) {
            <p role="status">{{ 'buy.processing' | t }}</p>
          }
          <p>{{ 'buy.unconfirmed' | t }}</p>
          <button type="button" (click)="check()" [disabled]="busy()">{{ 'buy.checkStatus' | t }}</button>
          <button type="button" class="secondary" (click)="reset()" [disabled]="busy()">{{ 'buy.startOver' | t }}</button>
        } @else {
          @if (notPaid() && !expired()) {
            <p role="status">{{ 'buy.notPaid' | t }}</p>
          }
          <button type="button" (click)="pay()" [disabled]="busy() || expired() || blocked()">{{ 'buy.confirm' | t }}</button>
          <button type="button" class="secondary" (click)="reset()" [disabled]="busy()">
            {{ (expired() || blocked() ? 'buy.newPrice' : 'common.cancel') | t }}
          </button>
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
  /** The last refresh failed: the price on screen is no longer the live one. */
  readonly old = signal(false);
  /** No price has arrived yet, and why. */
  readonly loadError = signal<string | null>(null);
  readonly quote = signal<Quote | null>(null);
  readonly expired = signal(false);
  readonly busy = signal(false);
  readonly formError = signal<string | null>(null);
  readonly error = signal<string | null>(null);
  readonly doneBalance = signal<number | null>(null);
  readonly purchase = signal<Purchase | null>(null);
  /** The checkout reported a payment that the server has not yet settled. */
  readonly proof = signal<PaymentProof | null>(null);
  readonly notPaid = signal(false);
  /** This price cannot be paid: the shop takes no online payment, or the price moved. */
  readonly blocked = signal(false);
  /** The server refused the checkout's proof: sending it again cannot help. */
  readonly rejected = signal(false);
  /** What was left of the purchase's lock when the purchase arrived, from the server's two times and our clock. */
  readonly lockMs = signal(0);
  private key = newKey();
  private lockStart = 0;
  private attempted = false;

  /** Where the money ended up, once the server knows. A lapsed, unpaid order shows as an expired price instead. */
  readonly settled = computed(() => {
    const state = this.purchase()?.state;
    return state && state !== 'awaiting_payment' && state !== 'expired' ? state : null;
  });
  readonly banner = computed(() => {
    if (this.settled()) return null;
    if (this.expired() && !this.proof()) return 'error.quoteExpired';
    return this.error() ?? (this.rejected() ? 'error.badPaymentProof' : null);
  });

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
  private readonly checkouts = inject(CHECKOUTS);
  private readonly now = inject(NOW);
  private readonly browser = isBrowser();
  private readonly document = inject(DOCUMENT);
  private readonly destroyRef = inject(DestroyRef);
  /** Asks for the display price again while the page is visible. None during server rendering. */
  private poller: Poller | null = null;

  async ngOnInit(): Promise<void> {
    if (!this.browser) return;
    this.metal.set(this.section().props.metals[0] ?? 'gold');
    const poller = new Poller(() => this.loadRates(), this.document);
    this.poller = poller;
    this.destroyRef.onDestroy(() => poller.stop());
    await poller.run();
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
      this.reset();
      this.quote.set(q);
      this.expired.set(q.expired);
    } catch (e) {
      this.formError.set(errorKey(e));
      if (e instanceof ApiError && e.code === 'market_closed') void this.poller?.run();
    } finally {
      this.busy.set(false);
    }
  }

  onExpired(): void {
    this.expired.set(true);
  }

  /** Start the purchase (once per quote) and open the shop's checkout for it. */
  async pay(): Promise<void> {
    const q = this.quote();
    if (!q || this.expired() || this.blocked() || this.proof() || this.settled() || this.busy()) return;
    this.busy.set(true);
    this.error.set(null);
    this.notPaid.set(false);
    try {
      const p = this.purchase() ?? (await this.start(q));
      if (p.state !== 'awaiting_payment') return await this.show(p);
      const checkout = this.checkouts[p.provider];
      if (!checkout || !p.order_id || !p.checkout_key) return this.refuse('error.paymentsUnavailable');
      // Whole seconds left of the server's lock. This is time, never money.
      const seconds = Math.floor((this.lockMs() - (this.now() - this.lockStart)) / 1000);
      if (seconds <= 0) return this.expired.set(true);
      let result: CheckoutResult;
      try {
        result = await checkout.open({ key: p.checkout_key, orderId: p.order_id, amountPaise: p.amount_paise, timeoutSeconds: seconds });
      } catch {
        return this.error.set('error.checkoutFailed');
      }
      if (!result.paid) {
        this.notPaid.set(true);
        // A payment approved in another app can arrive although the window was closed.
        return await this.show(await this.vault.getPurchase(p.uuid));
      }
      const proof = { payment_id: result.paymentId, signature: result.signature };
      this.proof.set(proof);
      await this.show(await this.vault.confirmPurchase(p.uuid, proof));
    } catch (e) {
      this.fail(e);
    } finally {
      this.busy.set(false);
    }
  }

  /** Ask again about a payment already made. Safe to repeat: the server credits it once. */
  async check(): Promise<void> {
    const p = this.purchase();
    const proof = this.proof();
    if (!p || !proof || this.busy()) return;
    this.busy.set(true);
    this.error.set(null);
    try {
      // A refused proof is not sent again; the gateway's own notice to the server may still have settled it.
      await this.show(await (this.rejected() ? this.vault.getPurchase(p.uuid) : this.vault.confirmPurchase(p.uuid, proof)));
    } catch (e) {
      this.fail(e);
    } finally {
      this.busy.set(false);
    }
  }

  reset(): void {
    this.quote.set(null);
    this.purchase.set(null);
    this.proof.set(null);
    this.notPaid.set(false);
    this.blocked.set(false);
    this.rejected.set(false);
    this.expired.set(false);
    this.error.set(null);
    this.doneBalance.set(null);
    this.attempted = false;
    this.key = newKey();
  }

  private async start(q: Quote): Promise<Purchase> {
    // Counted from the first attempt: a retry with the same key gets the lock the first one made.
    if (!this.attempted) this.lockStart = this.now();
    this.attempted = true;
    const p = await this.vault.createPurchase(
      { metal: q.metal, amount_paise: q.amount_paise, displayed_rate_paise_g: q.final_rate_paise_g },
      this.key,
    );
    const length = Date.parse(p.lock_expires_at) - Date.parse(p.created_at);
    this.lockMs.set(Math.max(0, length - (this.now() - this.lockStart)));
    this.lockStart = this.now();
    this.purchase.set(p);
    return p;
  }

  private async show(p: Purchase): Promise<void> {
    this.purchase.set(p);
    if (p.state === 'expired') this.expired.set(true);
    if (p.state !== 'paid') return;
    try {
      const b = await this.vault.balance();
      this.doneBalance.set(p.metal === 'gold' ? b.gold_mg : b.silver_mg);
    } catch {
      /* paid either way; the balance is on the vault page */
    }
  }

  private fail(e: unknown): void {
    const code = e instanceof ApiError ? e.code : '';
    // Both the quote and the purchase's lock answer 410 when they have run out.
    if (e instanceof ApiError && (code === 'quote_expired' || e.status === 410)) return this.expired.set(true);
    if (code === 'bad_payment_proof') this.rejected.set(true);
    if (code === 'payment_not_configured' || code === 'payment_provider_unavailable' || code === 'price_moved') {
      this.refuse(errorKey(e));
    } else {
      this.error.set(errorKey(e));
    }
    if (code === 'price_moved' || code === 'market_closed') void this.poller?.run();
  }

  private refuse(key: string): void {
    this.blocked.set(true);
    this.error.set(key);
  }

  /** Only the display price changes here: a locked quote and what the customer typed stay as they are. */
  private async loadRates(): Promise<void> {
    const wasPaused = this.pausedKey() !== null;
    try {
      this.rates.set(await this.api.rates());
    } catch (e) {
      if (this.rates().length) this.old.set(true);
      else this.loadError.set(errorKey(e));
      throw e;
    }
    this.old.set(false);
    this.loadError.set(null);
    // A "market closed" answer to an earlier try no longer holds once a paused metal is priced again.
    if (wasPaused && this.rate() && ['error.marketClosed', 'error.ratesPaused'].includes(this.formError() ?? '')) this.formError.set(null);
  }
}
