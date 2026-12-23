import { Component, inject, input, OnInit, signal } from '@angular/core';
import { SipSection } from '@digigold/config-schema';
import { errorKey } from '../../api/api-error';
import { Metal, Sip } from '../../api/types';
import { VAULT_API } from '../../api/vault-api';
import { formatPaise, rupeesToPaise } from '../../core/money';
import { isBrowser, newKey } from '../../core/shared';
import { TranslatePipe } from '../../i18n/translate.pipe';
import { ErrorBannerComponent } from './error-banner.component';

@Component({
  selector: 'app-sip-section',
  imports: [TranslatePipe, ErrorBannerComponent],
  template: `
    <section [class]="'cs v-' + section().variant" aria-labelledby="sip-h">
      <h2 id="sip-h">{{ section().props.titleKey | t }}</h2>
      <p>{{ 'sip.intro' | t }}</p>
      <app-error-banner [messageKey]="error()" />
      @if (sips(); as list) {
        <ul class="cs-list">
          @for (s of list; track s.uuid) {
            <li>
              {{ 'metal.' + s.metal | t }} · {{ money(s.amount_paise) }} · {{ 'sip.status.' + s.status | t }}
              @if (s.status !== 'cancelled') {
                @if (s.status === 'active') {
                  <button type="button" class="secondary" [disabled]="busy()" (click)="change(s, 'pause')">{{ 'sip.pause' | t }}</button>
                } @else {
                  <button type="button" class="secondary" [disabled]="busy()" (click)="change(s, 'resume')">{{ 'sip.resume' | t }}</button>
                }
                @if (confirming() === s.uuid) {
                  <button type="button" [disabled]="busy()" (click)="change(s, 'cancel')">{{ 'sip.confirmCancel' | t }}</button>
                } @else {
                  <button type="button" class="secondary" [disabled]="busy()" (click)="confirming.set(s.uuid)">{{ 'sip.cancel' | t }}</button>
                }
              }
            </li>
          }
        </ul>
      } @else if (!error()) {
        <p role="status">{{ 'common.loading' | t }}</p>
      }
      <form (submit)="$event.preventDefault(); create()" novalidate>
        <label for="sip-metal">{{ 'buy.metal' | t }}</label>
        <select id="sip-metal" (change)="metal.set($any($event.target).value); changed()">
          @for (m of section().props.metals; track m) {
            <option [value]="m">{{ 'metal.' + m | t }}</option>
          }
        </select>
        <label for="sip-amount">{{ 'sip.amount' | t }}</label>
        <input id="sip-amount" inputmode="decimal" autocomplete="off" [value]="amountText()"
          (input)="amountText.set($any($event.target).value); changed()" />
        <app-error-banner [messageKey]="formError()" />
        <button type="submit" [disabled]="busy()">{{ 'sip.start' | t }}</button>
      </form>
    </section>
  `,
})
export class SipSectionComponent implements OnInit {
  readonly section = input.required<SipSection>();
  readonly money = formatPaise;
  readonly sips = signal<Sip[] | null>(null);
  readonly metal = signal<Metal>('gold');
  readonly amountText = signal('');
  readonly busy = signal(false);
  readonly error = signal<string | null>(null);
  readonly formError = signal<string | null>(null);
  /** The plan whose cancel button was pressed once: cancelling cannot be undone. */
  readonly confirming = signal<string | null>(null);
  private readonly api = inject(VAULT_API);
  private readonly browser = isBrowser();
  private key = newKey();

  async ngOnInit(): Promise<void> {
    if (!this.browser) return;
    this.metal.set(this.section().props.metals[0] ?? 'gold');
    try {
      this.sips.set(await this.api.sips());
    } catch (e) {
      this.error.set(errorKey(e));
    }
  }

  /** A changed request is a different request, so it needs a new idempotency key. */
  changed(): void {
    this.key = newKey();
  }

  async change(plan: Sip, action: 'pause' | 'resume' | 'cancel'): Promise<void> {
    if (this.busy()) return;
    this.busy.set(true);
    this.error.set(null);
    try {
      const run = { pause: () => this.api.pauseSip(plan.uuid), resume: () => this.api.resumeSip(plan.uuid), cancel: () => this.api.cancelSip(plan.uuid) };
      const changed = await run[action]();
      this.sips.update((l) => (l ?? []).map((s) => (s.uuid === plan.uuid ? changed : s)));
      this.confirming.set(null);
    } catch (e) {
      this.error.set(errorKey(e));
    } finally {
      this.busy.set(false);
    }
  }

  async create(): Promise<void> {
    if (this.busy()) return;
    this.formError.set(null);
    const paise = rupeesToPaise(this.amountText());
    if (paise === null) return this.formError.set('error.invalidAmount');
    this.busy.set(true);
    try {
      const s = await this.api.createSip({ metal: this.metal(), amount_paise: paise }, this.key);
      this.sips.update((l) => [...(l ?? []).filter((x) => x.uuid !== s.uuid), s]);
      this.key = newKey();
      this.amountText.set('');
    } catch (e) {
      this.formError.set(errorKey(e));
    } finally {
      this.busy.set(false);
    }
  }
}
