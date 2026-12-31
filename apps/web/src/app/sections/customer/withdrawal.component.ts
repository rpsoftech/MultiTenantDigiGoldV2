import { isPlatformBrowser } from '@angular/common';
import { Component, computed, inject, input, PLATFORM_ID, signal } from '@angular/core';
import { PayoutType, WithdrawalSection } from '@digigold/config-schema';
import { ApiClient } from '../../api/api-client';
import { errorKey } from '../../api/api-error';
import { Metal, Withdrawal } from '../../api/types';
import { CustomerAuthService } from '../../auth/customer-auth.service';
import { formatMg, gramsToMg } from '../../core/money';
import { newKey } from '../../core/shared';
import { TranslatePipe } from '../../i18n/translate.pipe';
import { CountdownComponent } from './countdown.component';
import { ErrorBannerComponent } from './error-banner.component';

/**
 * Redeem at the counter. The server returns a one time code once; the customer reads it out at the
 * counter and staff complete the request. Nothing is debited until then. A request the shop is reviewing
 * shows that instead of a code: a new code is sent by message when the review is over.
 */
@Component({
  selector: 'app-withdrawal-section',
  imports: [TranslatePipe, CountdownComponent, ErrorBannerComponent],
  template: `
    <section [class]="'cs v-' + section().variant" aria-labelledby="wd-h">
      <h2 id="wd-h">{{ section().props.titleKey | t }}</h2>
      @if (created(); as w) {
        @if (w.on_hold) {
          <p role="status">{{ 'withdrawal.underReview' | t }}</p>
          <p>{{ mg(w.quantity_mg) }} · {{ 'metal.' + w.metal | t }} · {{ 'payout.' + w.payout_type | t }}</p>
        } @else {
          <p>{{ 'withdrawal.showCode' | t }}</p>
          <p class="cs-otp" role="status" [attr.aria-label]="'withdrawal.code' | t">{{ w.otp }}</p>
          <p>{{ mg(w.quantity_mg) }} · {{ 'metal.' + w.metal | t }} · {{ 'payout.' + w.payout_type | t }}</p>
          @if (!codeExpired()) {
            <app-countdown [durationMs]="ttlMs()" labelKey="withdrawal.codeEnds" (expired)="codeExpired.set(true)" />
          }
          <app-error-banner [messageKey]="codeExpired() ? 'error.codeExpired' : null" />
        }
        <button type="button" (click)="reset()">{{ 'withdrawal.another' | t }}</button>
      } @else {
        @if (held().length) {
          <h3>{{ 'withdrawal.underReviewTitle' | t }}</h3>
          <p>{{ 'withdrawal.underReview' | t }}</p>
          <ul class="cs-held">
            @for (h of held(); track h.uuid) {
              <li>{{ mg(h.quantity_mg) }} · {{ 'metal.' + h.metal | t }} · {{ 'payout.' + h.payout_type | t }}</li>
            }
          </ul>
        }
        <form (submit)="$event.preventDefault(); submit()" novalidate>
          <label for="wd-metal">{{ 'buy.metal' | t }}</label>
          <select id="wd-metal" (change)="metal.set($any($event.target).value); changed()">
            @for (m of section().props.metals; track m) {
              <option [value]="m" [selected]="m === (metal() ?? section().props.metals[0])">{{ 'metal.' + m | t }}</option>
            }
          </select>
          <label for="wd-qty">{{ 'withdrawal.grams' | t }}</label>
          <input id="wd-qty" inputmode="decimal" autocomplete="off" [value]="gramsText()"
            (input)="gramsText.set($any($event.target).value); changed()" />
          <label for="wd-payout">{{ 'withdrawal.payout' | t }}</label>
          <select id="wd-payout" (change)="payout.set($any($event.target).value); changed()">
            @for (p of section().props.payoutTypes; track p) {
              <option [value]="p" [selected]="p === (payout() ?? section().props.payoutTypes[0])">{{ 'payout.' + p | t }}</option>
            }
          </select>
          <app-error-banner [messageKey]="error()" />
          <button type="submit" [disabled]="busy()">{{ 'withdrawal.request' | t }}</button>
        </form>
      }
    </section>
  `,
})
export class WithdrawalSectionComponent {
  readonly section = input.required<WithdrawalSection>();
  readonly mg = formatMg;
  readonly metal = signal<Metal | null>(null);
  readonly payout = signal<PayoutType | null>(null);
  readonly gramsText = signal('');
  readonly busy = signal(false);
  readonly error = signal<string | null>(null);
  readonly created = signal<Withdrawal | null>(null);
  readonly codeExpired = signal(false);
  readonly ttlMs = computed(() => {
    const w = this.created();
    return w ? Math.max(0, Date.parse(w.expires_at) - Date.parse(w.created_at)) : 0;
  });
  /** The customer's requests the shop is still reviewing. */
  readonly held = signal<Withdrawal[]>([]);
  private readonly api = inject(ApiClient);
  private readonly auth = inject(CustomerAuthService);
  private readonly browser = isPlatformBrowser(inject(PLATFORM_ID));
  private key = newKey();

  constructor() {
    void this.loadHeld();
  }

  private async loadHeld(): Promise<void> {
    if (!this.browser || !this.auth.signedIn()) return;
    try {
      this.held.set((await this.api.listWithdrawals()).filter((w) => w.on_hold));
    } catch {
      /* the list is extra: asking to withdraw still works and reports its own errors */
    }
  }

  /** A changed request is a different request, so it needs a new idempotency key. */
  changed(): void {
    this.key = newKey();
  }

  async submit(): Promise<void> {
    if (this.busy()) return;
    this.error.set(null);
    const mg = gramsToMg(this.gramsText());
    if (mg === null) return this.error.set('error.invalidQuantity');
    this.busy.set(true);
    try {
      const w = await this.api.createWithdrawal(
        {
          metal: this.metal() ?? this.section().props.metals[0]!,
          quantity_mg: mg,
          payout_type: this.payout() ?? this.section().props.payoutTypes[0]!,
        },
        this.key,
      );
      this.codeExpired.set(false);
      this.created.set(w);
    } catch (e) {
      this.error.set(errorKey(e));
    } finally {
      this.busy.set(false);
    }
  }

  reset(): void {
    this.created.set(null);
    this.gramsText.set('');
    this.metal.set(null);
    this.payout.set(null);
    this.key = newKey();
    void this.loadHeld();
  }
}
