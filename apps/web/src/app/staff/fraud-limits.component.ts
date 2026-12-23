import { DatePipe } from '@angular/common';
import { Component, inject, output, signal } from '@angular/core';
import { ApiError } from '../api/api-error';
import { isBrowser } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { FraudApi } from './fraud-api';
import { fraudErrorKey } from './fraud-error';
import { fieldId, GROUPS, LimitsForm, limitsForm, limitsFrom } from './fraud-form';
import { FraudSettingsVersion } from './fraud-types';

/** The limits the rules run on. A save is a new version; old ones are kept and listed. */
@Component({
  selector: 'app-fraud-limits',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent],
  template: `
    <section class="limits">
      <h2>{{ 'fraud.limits.title' | t }}</h2>
      <app-error-banner [messageKey]="error()" />
      @if (stored(); as s) {
        @if (s.default) {
          <p class="unset">{{ 'fraud.limits.default' | t }}</p>
        }
        <form (submit)="$event.preventDefault(); save()" novalidate>
          @for (g of groups; track g.group) {
            <fieldset>
              <legend>{{ 'fraud.group.' + g.group | t }}</legend>
              @for (f of g.switches; track f.key) {
                <label class="check">
                  <input type="checkbox" [id]="'fl-' + id(f)" [checked]="form()[id(f)] === true"
                    (change)="edit(id(f), $any($event.target).checked)" />
                  {{ 'fraud.limit.' + id(f) | t }}
                </label>
              }
              @for (f of g.limits; track f.key) {
                <label [for]="'fl-' + id(f)">{{ 'fraud.limit.' + id(f) | t }}</label>
                <input [id]="'fl-' + id(f)" [attr.inputmode]="f.decimals ? 'decimal' : 'numeric'" [value]="form()[id(f)]"
                  [attr.aria-invalid]="invalid() === id(f) || null" (input)="edit(id(f), $any($event.target).value)" />
              }
            </fieldset>
          }
          <label for="fl-note">{{ 'fraud.limits.note' | t }}</label>
          <input id="fl-note" maxlength="500" [value]="note()" (input)="note.set($any($event.target).value)" />
          @if (invalid(); as field) {
            <p class="cs-error" role="alert">{{ 'fraud.error.limit' | t }} {{ 'fraud.limit.' + field | t }}</p>
          }
          <app-error-banner [messageKey]="saveError()" />
          @if (saved()) {
            <p role="status">{{ 'fraud.limits.saved' | t }}</p>
          }
          <button type="submit" [disabled]="busy()">{{ 'fraud.limits.save' | t }}</button>
        </form>
      } @else if (!error()) {
        <p class="loading" role="status">{{ 'fraud.loading' | t }}</p>
      }
      <app-error-banner class="history-error" [messageKey]="historyError()" />
      @if (history().length) {
        <h3>{{ 'fraud.history.title' | t }}</h3>
        <ul class="history">
          @for (v of history(); track v.version) {
            <li>
              {{ 'fraud.history.version' | t }} {{ v.version }} ·
              <time [attr.datetime]="v.created_at">{{ v.created_at | date: 'd MMM y, h:mm a' : '+0530' }}</time>
              @if (v.note) {
                <span>· {{ v.note }}</span>
              }
            </li>
          }
        </ul>
      }
    </section>
  `,
  styles: `.check { font-weight: 400; } .check input { display: inline; width: auto; margin-right: 0.5rem; }`,
})
export class FraudLimitsComponent {
  readonly signedOut = output<void>();
  readonly groups = GROUPS;
  readonly id = fieldId;
  readonly stored = signal<FraudSettingsVersion | null>(null);
  readonly history = signal<FraudSettingsVersion[]>([]);
  readonly form = signal<LimitsForm>({});
  readonly note = signal('');
  readonly error = signal<string | null>(null);
  readonly saveError = signal<string | null>(null);
  /** Apart from the others: a save stands even when the list of earlier ones cannot be read. */
  readonly historyError = signal<string | null>(null);
  readonly invalid = signal<string | null>(null);
  readonly saved = signal(false);
  readonly busy = signal(false);
  private readonly api = inject(FraudApi);

  constructor() {
    if (isBrowser()) void this.load();
  }

  edit(field: string, value: string | boolean): void {
    this.form.update((f) => ({ ...f, [field]: value }));
    this.saved.set(false);
  }

  async save(): Promise<void> {
    if (this.busy()) return;
    this.saved.set(false);
    this.saveError.set(null);
    const r = limitsFrom(this.form());
    this.invalid.set('invalid' in r ? fieldId(r.invalid) : null);
    if ('invalid' in r) return;
    this.busy.set(true);
    try {
      this.show(await this.api.saveSettings(r.settings, this.note().trim()));
      this.note.set('');
      this.saved.set(true);
      await this.loadHistory();
    } catch (e) {
      this.fail(e, this.saveError);
    } finally {
      this.busy.set(false);
    }
  }

  private show(v: FraudSettingsVersion): void {
    this.stored.set(v);
    this.form.set(limitsForm(v.settings));
  }

  private async load(): Promise<void> {
    try {
      this.show(await this.api.settings());
      await this.loadHistory();
    } catch (e) {
      this.fail(e, this.error);
    }
  }

  private async loadHistory(): Promise<void> {
    this.historyError.set(null);
    try {
      this.history.set(await this.api.history());
    } catch (e) {
      this.fail(e, this.historyError);
    }
  }

  private fail(e: unknown, into: { set(key: string): void }): void {
    if (e instanceof ApiError && e.status === 401) this.signedOut.emit();
    else into.set(fraudErrorKey(e));
  }
}
