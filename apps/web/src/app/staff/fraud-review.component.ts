import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { Router } from '@angular/router';
import { ApiError } from '../api/api-error';
import { formatMg, formatPaise } from '../core/money';
import { isBrowser } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { FraudApi } from './fraud-api';
import { fraudErrorKey } from './fraud-error';
import { FraudLimitsComponent } from './fraud-limits.component';
import { FlagRule, FlagStatus, FraudFlag, Resolution } from './fraud-types';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';
import { StaffNavComponent } from './staff-nav.component';

interface Fact {
  key: string;
  value: string;
  /** Set when the value itself is to be translated. */
  translate: boolean;
}

/** What a rule looked at, shown the way a person reads it. */
function facts(inputs: FraudFlag['inputs']): Fact[] {
  return Object.entries(inputs).map(([key, v]) => {
    if (key === 'metal') return { key, value: `metal.${v}`, translate: true };
    return { key, value: amount(key, v), translate: false };
  });
}

/** Money and metal by the key's unit. A value that is not a whole number is shown as it came. */
function amount(key: string, v: string | number): string {
  try {
    if (key.endsWith('_paise')) return formatPaise(v);
    if (key.endsWith('_mg')) return formatMg(v);
  } catch {
    /* not an integer */
  }
  return String(v);
}

/** The shop owner reviews fraud flags and sets the limits. The server checks and audits every change. */
@Component({
  selector: 'app-fraud-review',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, FraudLimitsComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'fraud.title' | t }}</h1>
      @if (signedIn()) {
        <app-error-banner [messageKey]="error()" />
        @if (selected(); as f) {
          <section class="detail">
            <button type="button" class="back" (click)="close()">{{ 'fraud.back' | t }}</button>
            <h2>{{ 'fraud.reason.' + f.reason_code | t }}</h2>
            <dl class="cs-rows">
              <div><dt>{{ 'fraud.col.rule' | t }}</dt><dd>{{ 'fraud.rule.' + f.rule | t }}</dd></div>
              <div><dt>{{ 'fraud.col.severity' | t }}</dt><dd>{{ 'fraud.severity.' + f.severity | t }}</dd></div>
              <div><dt>{{ 'fraud.col.status' | t }}</dt><dd class="status">{{ 'fraud.status.' + f.status | t }}</dd></div>
              <div><dt>{{ 'fraud.hold' | t }}</dt><dd class="hold">{{ 'fraud.hold.' + f.hold | t }}</dd></div>
              <div>
                <dt>{{ 'fraud.col.raised' | t }}</dt>
                <dd><time [attr.datetime]="f.created_at">{{ f.created_at | date: 'd MMM y, h:mm a' : '+0530' }}</time></dd>
              </div>
              @if (f.customer_uuid) {
                <div><dt>{{ 'fraud.customer' | t }}</dt><dd>{{ f.customer_uuid }}</dd></div>
              }
              @if (f.withdrawal_uuid) {
                <div><dt>{{ 'fraud.withdrawal' | t }}</dt><dd>{{ f.withdrawal_uuid }}</dd></div>
              }
              @for (x of facts(f.inputs); track x.key) {
                <div class="fact"><dt>{{ 'fraud.input.' + x.key | t }}</dt><dd>{{ x.translate ? (x.value | t) : x.value }}</dd></div>
              }
              <div><dt>{{ 'fraud.ruleVersion' | t }}</dt><dd>{{ f.rule_version }}</dd></div>
              <div><dt>{{ 'fraud.settingsVersion' | t }}</dt><dd>{{ f.settings_version }}</dd></div>
            </dl>
            @if (f.decisions?.length) {
              <h3>{{ 'fraud.decisions' | t }}</h3>
              <ul class="decisions">
                @for (d of f.decisions; track d.uuid) {
                  <li>
                    {{ 'fraud.decision.' + d.decision | t }} · {{ 'fraud.actor.' + d.actor_type | t }} ·
                    <time [attr.datetime]="d.created_at">{{ d.created_at | date: 'd MMM y, h:mm a' : '+0530' }}</time>
                    @if (d.note) {
                      <p>{{ d.note }}</p>
                    }
                  </li>
                }
              </ul>
            }
            @if (f.status === 'open') {
              <form (submit)="$event.preventDefault()" novalidate>
                <label for="fr-note">{{ 'fraud.note' | t }}</label>
                <input id="fr-note" required maxlength="1000" [value]="note()" (input)="note.set($any($event.target).value)" />
                <p>{{ 'fraud.resolveHelp' | t }}</p>
                <app-error-banner [messageKey]="resolveError()" />
                <button type="button" class="dismiss" [disabled]="busy()" (click)="resolve('dismissed')">
                  {{ 'fraud.dismiss' | t }}
                </button>
                <button type="button" class="secondary confirm" [disabled]="busy()" (click)="resolve('confirmed')">
                  {{ 'fraud.confirm' | t }}
                </button>
              </form>
            } @else {
              <app-error-banner [messageKey]="resolveError()" />
              @if (f.resolution_note) {
                <p class="resolution">{{ 'fraud.note' | t }}: {{ f.resolution_note }}</p>
              }
            }
          </section>
        } @else {
          <label for="fr-status">{{ 'fraud.col.status' | t }}</label>
          <select id="fr-status" (change)="filter($any($event.target).value, rule())">
            @for (s of statuses; track s) {
              <option [value]="s" [selected]="s === status()">{{ 'fraud.status.' + (s || 'all') | t }}</option>
            }
          </select>
          <label for="fr-rule">{{ 'fraud.col.rule' | t }}</label>
          <select id="fr-rule" (change)="filter(status(), $any($event.target).value)">
            @for (r of rules; track r) {
              <option [value]="r" [selected]="r === rule()">{{ 'fraud.rule.' + (r || 'all') | t }}</option>
            }
          </select>
          @if (flags(); as list) {
            @if (!list.length) {
              <p class="empty">{{ 'fraud.empty' | t }}</p>
            } @else {
              <ul class="flags">
                @for (f of list; track f.uuid) {
                  <li [attr.data-flag]="f.uuid">
                    <button type="button" class="secondary" (click)="open(f.uuid)">{{ 'fraud.reason.' + f.reason_code | t }}</button>
                    <span>
                      {{ 'fraud.severity.' + f.severity | t }} · {{ 'fraud.status.' + f.status | t }} ·
                      {{ 'fraud.hold.' + f.hold | t }} ·
                      <time [attr.datetime]="f.created_at">{{ f.created_at | date: 'd MMM y, h:mm a' : '+0530' }}</time>
                    </span>
                  </li>
                }
              </ul>
            }
            @if (cursor()) {
              <button type="button" class="more" [disabled]="busy()" (click)="more()">{{ 'fraud.more' | t }}</button>
            }
          } @else if (!error()) {
            <p class="loading" role="status">{{ 'fraud.loading' | t }}</p>
          }
        }
        <app-fraud-limits (signedOut)="toLogin()" />
        <p><button type="button" class="signout" (click)="signOut()">{{ 'staff.signOut' | t }}</button></p>
      }
    </main>
  `,
})
export class FraudReviewComponent {
  readonly statuses = ['open', 'dismissed', 'confirmed', ''] as const;
  readonly rules = ['', 'velocity', 'duplicate_account', 'unusual_withdrawal'] as const;
  readonly facts = facts;
  readonly status = signal<FlagStatus | ''>('open');
  readonly rule = signal<FlagRule | ''>('');
  /** Null until the first page is here. */
  readonly flags = signal<FraudFlag[] | null>(null);
  readonly cursor = signal<string | undefined>(undefined);
  readonly selected = signal<FraudFlag | null>(null);
  readonly note = signal('');
  readonly error = signal<string | null>(null);
  readonly resolveError = signal<string | null>(null);
  readonly busy = signal(false);
  private readonly api = inject(FraudApi);
  private readonly staff = inject(StaffApi);
  private readonly router = inject(Router);
  readonly signedIn = inject(StaffAuthService).signedIn;
  /** Answers to an older question are dropped: only the latest list and the latest opened flag are shown. */
  private listSeq = 0;
  private openSeq = 0;

  constructor() {
    if (!isBrowser()) return;
    if (!this.signedIn()) void this.toLogin();
    else void this.load();
  }

  filter(status: FlagStatus | '', rule: FlagRule | ''): void {
    this.status.set(status);
    this.rule.set(rule);
    this.flags.set(null);
    this.cursor.set(undefined);
    void this.load();
  }

  async more(): Promise<void> {
    const cursor = this.cursor();
    if (!cursor || this.busy()) return;
    this.busy.set(true);
    try {
      await this.load(cursor);
    } finally {
      this.busy.set(false);
    }
  }

  async open(uuid: string): Promise<void> {
    const seq = ++this.openSeq;
    this.error.set(null);
    this.resolveError.set(null);
    this.note.set('');
    try {
      const f = await this.api.flag(uuid);
      if (seq === this.openSeq) this.selected.set(f);
    } catch (e) {
      if (seq === this.openSeq) await this.fail(e, this.error);
    }
  }

  close(): void {
    this.openSeq++;
    this.selected.set(null);
    this.resolveError.set(null);
  }

  async resolve(resolution: Resolution): Promise<void> {
    const f = this.selected();
    if (!f || this.busy()) return;
    const note = this.note().trim();
    if (!note) return this.resolveError.set('fraud.error.noteRequired');
    this.busy.set(true);
    this.resolveError.set(null);
    // The owner may close this flag or open another before the answer is here.
    const seq = this.openSeq;
    try {
      const done = await this.api.resolve(f.uuid, resolution, note);
      await this.refresh(done, seq);
    } catch (e) {
      // Someone else closed it first: show what they decided.
      if (e instanceof ApiError && e.code === 'already_resolved') await this.refresh(f, seq);
      if (seq === this.openSeq || (e instanceof ApiError && e.status === 401)) await this.fail(e, this.resolveError);
    } finally {
      this.busy.set(false);
    }
  }

  async signOut(): Promise<void> {
    await this.staff.logout();
    await this.router.navigateByUrl('/admin/login');
  }

  async toLogin(): Promise<void> {
    await this.router.navigate(['/admin/login'], { queryParams: { return: '/admin/fraud' } });
  }

  /** Read the list the flag may have left, and the flag again for its full decision record if it is still shown. */
  private async refresh(flag: FraudFlag, seq: number): Promise<void> {
    await this.load();
    if (seq !== this.openSeq) return;
    try {
      const f = await this.api.flag(flag.uuid);
      if (seq === this.openSeq) this.selected.set(f);
    } catch (e) {
      if (seq !== this.openSeq) return;
      // The decision is saved: show the answer to it even when reading it again fails.
      this.selected.set(flag);
      await this.fail(e, this.error);
    }
  }

  /** Without a cursor the list starts over, with one the next page is added. */
  private async load(cursor?: string): Promise<void> {
    const seq = ++this.listSeq;
    this.error.set(null);
    try {
      const page = await this.api.flags({ status: this.status(), rule: this.rule(), cursor });
      if (seq !== this.listSeq) return;
      this.flags.update((all) => (cursor ? [...(all ?? []), ...page.items] : page.items));
      this.cursor.set(page.next_cursor);
    } catch (e) {
      if (seq === this.listSeq) await this.fail(e, this.error);
    }
  }

  private async fail(e: unknown, into: { set(key: string): void }): Promise<void> {
    if (e instanceof ApiError && e.status === 401) await this.toLogin();
    else into.set(fraudErrorKey(e));
  }
}
