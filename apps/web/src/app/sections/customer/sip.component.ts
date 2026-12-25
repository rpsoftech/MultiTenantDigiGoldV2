import { Component, inject, input, OnInit, signal } from '@angular/core';
import { SipSection } from '@digigold/config-schema';
import { errorKey } from '../../api/api-error';
import { Metal, Sip, SipFrequency, SipRequest } from '../../api/types';
import { VAULT_API } from '../../api/vault-api';
import { formatPaise, rupeesToPaise } from '../../core/money';
import { isBrowser, newKey } from '../../core/shared';
import { firstDebit } from '../../core/sip-date';
import { TranslatePipe } from '../../i18n/translate.pipe';
import { ErrorBannerComponent } from './error-banner.component';

/** Every new plan debits at this time, India time. It is sent with the request, so what is shown is what is saved. */
const RUN_TIME = '10:00';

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
              {{ 'metal.' + s.metal | t }} · {{ money(s.amount_paise) }} · {{ 'sip.frequency.' + s.frequency | t }}
              @if (s.day_of_week) {
                · {{ 'sip.weekday.' + s.day_of_week | t }}
              }
              @if (s.day_of_month) {
                · {{ 'sip.onDay' | t }} {{ s.day_of_month }}
              }
              · {{ 'sip.status.' + s.status | t }}
              @if (s.status === 'active' && s.next_run_at) {
                · {{ 'sip.next' | t }}: <time [attr.datetime]="s.next_run_at">{{ day(s.next_run_at) }}, {{ s.run_time }}</time>
              }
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
        <label for="sip-frequency">{{ 'sip.howOften' | t }}</label>
        <select id="sip-frequency" (change)="frequency.set($any($event.target).value); changed()">
          @for (f of frequencies; track f) {
            <option [value]="f">{{ 'sip.frequency.' + f | t }}</option>
          }
        </select>
        @if (frequency() === 'weekly') {
          <label for="sip-weekday">{{ 'sip.weekdayLabel' | t }}</label>
          <select id="sip-weekday" (change)="weekday.set(+$any($event.target).value); changed()">
            @for (d of weekdays; track d) {
              <option [value]="d" [selected]="d === weekday()">{{ 'sip.weekday.' + d | t }}</option>
            }
          </select>
        }
        @if (frequency() === 'monthly') {
          <label for="sip-day">{{ 'sip.monthDay' | t }}</label>
          <select id="sip-day" (change)="monthDay.set(+$any($event.target).value); changed()">
            @for (d of monthDays; track d) {
              <option [value]="d" [selected]="d === monthDay()">{{ d }}</option>
            }
          </select>
          <p>{{ 'sip.weekendMoves' | t }}</p>
        }
        <p class="cs-first-debit">
          {{ 'sip.firstDebit' | t }}: <strong><time>{{ day(first()) }}, {{ runTime }}</time></strong> {{ 'sip.indiaTime' | t }}
          <small>{{ 'sip.holidays' | t }}</small>
        </p>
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
  readonly frequency = signal<SipFrequency>('daily');
  readonly weekday = signal(1);
  readonly monthDay = signal(1);
  readonly frequencies: SipFrequency[] = ['daily', 'weekly', 'monthly'];
  readonly weekdays = [1, 2, 3, 4, 5];
  readonly monthDays = Array.from({ length: 28 }, (_, i) => i + 1);
  readonly runTime = RUN_TIME;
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

  /** The calendar day in India of a time, with its weekday. */
  day(at: string | Date): string {
    return new Date(at).toLocaleDateString('en-IN', { timeZone: 'Asia/Kolkata', weekday: 'short', day: 'numeric', month: 'short', year: 'numeric' });
  }

  /** When the plan in the form would first debit. */
  first(): Date {
    return firstDebit(this.schedule(), Date.now());
  }

  /** The schedule fields of the request: a day only for the frequency that has one. */
  private schedule(): Omit<SipRequest, 'metal' | 'amount_paise'> {
    const frequency = this.frequency();
    return {
      frequency,
      run_time: RUN_TIME,
      ...(frequency === 'weekly' && { day_of_week: this.weekday() }),
      ...(frequency === 'monthly' && { day_of_month: this.monthDay() }),
    };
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
      const s = await this.api.createSip({ metal: this.metal(), amount_paise: paise, ...this.schedule() }, this.key);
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
