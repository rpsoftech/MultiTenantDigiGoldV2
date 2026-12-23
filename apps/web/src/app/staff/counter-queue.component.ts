import { DatePipe } from '@angular/common';
import { Component, inject, signal, WritableSignal } from '@angular/core';
import { ApiError } from '../api/api-error';
import { formatMg, formatPaise } from '../core/money';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { CounterApi } from './counter-api';
import { CLOSED_CODES, COUNTER_ERRORS } from './counter-errors';
import { CounterNavComponent } from './counter-nav.component';
import { QueueItem, WithdrawalResult } from './counter-types';
import { staffPage } from './staff-page';

/** The withdrawals waiting at the counter. */
@Component({
  selector: 'app-counter-queue',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, CounterNavComponent],
  template: `
    <main class="cs">
      <app-counter-nav />
      <h1>{{ 'counter.queueTitle' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (done(); as d) {
        <section class="receipt">
          <h2>{{ 'counter.done' | t }}</h2>
          <dl class="cs-rows">
            <div><dt>{{ 'counter.id' | t }}</dt><dd data-value>{{ d.uuid }}</dd></div>
            <div><dt>{{ 'counter.quantity' | t }}</dt><dd>{{ mg(d.quantity_mg) }}</dd></div>
            <div><dt>{{ 'counter.payout' | t }}</dt><dd>{{ 'payout.' + d.payout_type | t }}</dd></div>
            @if (d.value_paise !== undefined) {
              <div><dt>{{ 'counter.payoutValue' | t }}</dt><dd class="value">{{ paise(d.value_paise) }}</dd></div>
            }
            @if (d.rate_paise_g !== undefined) {
              <div><dt>{{ 'counter.rate' | t }}</dt><dd>{{ paise(d.rate_paise_g) }}</dd></div>
            }
            @if (d.balance_mg !== undefined) {
              <div><dt>{{ 'counter.balance' | t }}</dt><dd>{{ mg(d.balance_mg) }}</dd></div>
            }
          </dl>
          <button type="button" class="close" (click)="done.set(null)">{{ 'counter.close' | t }}</button>
        </section>
      }
      <button type="button" class="refresh" [disabled]="page.busy()" (click)="load()">{{ 'counter.refresh' | t }}</button>
      @if (items(); as list) {
        @if (!list.length) {
          <p class="empty">{{ 'counter.empty' | t }}</p>
        }
        @for (w of list; track w.uuid) {
          <section [attr.data-withdrawal]="w.uuid">
            <h2 data-value>{{ w.customer_name || w.customer_phone }}</h2>
            <dl class="cs-rows">
              <div><dt>{{ 'counter.phone' | t }}</dt><dd data-value>{{ w.customer_phone }}</dd></div>
              <div><dt>{{ 'counter.customer' | t }}</dt><dd data-value>{{ w.customer_uuid }}</dd></div>
              <div><dt>{{ 'counter.status' | t }}</dt><dd class="status">{{ 'counter.status.' + w.status | t }}</dd></div>
              <div><dt>{{ 'counter.metal' | t }}</dt><dd>{{ 'metal.' + w.metal | t }}</dd></div>
              <div><dt>{{ 'counter.quantity' | t }}</dt><dd>{{ mg(w.quantity_mg) }}</dd></div>
              <div><dt>{{ 'counter.payout' | t }}</dt><dd>{{ 'payout.' + w.payout_type | t }}</dd></div>
              <div><dt>{{ 'counter.expires' | t }}</dt><dd><time>{{ w.expires_at | date: 'd MMM y, h:mm a' : '+0530' }}</time></dd></div>
            </dl>
            @if (w.on_hold) {
              <p class="hold">{{ 'counter.onHold' | t }}</p>
            }
            @if (w.status === 'requested' && !w.on_hold) {
              <button type="button" class="accept" [disabled]="page.busy()" (click)="accept(w)">{{ 'counter.accept' | t }}</button>
            } @else if (w.status === 'accepted' && !w.on_hold) {
              <form class="complete" (submit)="$event.preventDefault(); complete(w)" novalidate>
                <label [for]="'code-' + w.uuid">{{ 'counter.code' | t }}</label>
                <input [id]="'code-' + w.uuid" class="code" inputmode="numeric" maxlength="6" autocomplete="off"
                  [value]="codes()[w.uuid] ?? ''" (input)="set(codes, w.uuid, $any($event.target).value)" />
                <label [for]="'note-' + w.uuid">{{ 'counter.note' | t }}</label>
                <input [id]="'note-' + w.uuid" class="note" maxlength="300"
                  [value]="notes()[w.uuid] ?? ''" (input)="set(notes, w.uuid, $any($event.target).value)" />
                <button type="submit" [disabled]="page.busy()">{{ 'counter.complete' | t }}</button>
              </form>
            }
            @if (rejecting() === w.uuid) {
              <label [for]="'reason-' + w.uuid">{{ 'counter.reason' | t }}</label>
              <input [id]="'reason-' + w.uuid" class="reason" maxlength="300"
                [value]="reasons()[w.uuid] ?? ''" (input)="set(reasons, w.uuid, $any($event.target).value)" />
              <button type="button" class="reject-yes" [disabled]="page.busy()" (click)="reject(w)">{{ 'counter.confirmReject' | t }}</button>
              <button type="button" class="secondary" (click)="rejecting.set(null)">{{ 'counter.keep' | t }}</button>
            } @else {
              <button type="button" class="secondary reject" [disabled]="page.busy()" (click)="rejecting.set(w.uuid)">{{ 'counter.reject' | t }}</button>
            }
          </section>
        }
        @if (more()) {
          <p>{{ 'counter.more' | t }}</p>
        }
      }
    </main>
  `,
})
export class CounterQueueComponent {
  readonly paise = formatPaise;
  readonly mg = formatMg;
  /** Null until the queue is here. */
  readonly items = signal<QueueItem[] | null>(null);
  readonly more = signal(false);
  readonly done = signal<WithdrawalResult | null>(null);
  readonly rejecting = signal<string | null>(null);
  readonly codes = signal<Record<string, string>>({});
  readonly notes = signal<Record<string, string>>({});
  readonly reasons = signal<Record<string, string>>({});
  private readonly api = inject(CounterApi);
  /** Only the answer to the latest read is shown. */
  private readSeq = 0;
  readonly page = staffPage('/admin/withdrawals');

  constructor() {
    if (this.page.open()) void this.page.attempt(() => this.read(), COUNTER_ERRORS);
  }

  set(into: WritableSignal<Record<string, string>>, uuid: string, value: string): void {
    into.update((all) => ({ ...all, [uuid]: value }));
  }

  async load(): Promise<void> {
    await this.page.change(() => this.read(), COUNTER_ERRORS);
  }

  async accept(w: QueueItem): Promise<void> {
    await this.page.change(() => this.act(w.uuid, () => this.api.accept(w.uuid)), COUNTER_ERRORS);
  }

  async complete(w: QueueItem): Promise<void> {
    const code = (this.codes()[w.uuid] ?? '').trim();
    if (!/^\d{6}$/.test(code)) return this.page.error.set('counter.error.code');
    const note = (this.notes()[w.uuid] ?? '').trim();
    await this.page.change(
      () =>
        this.act(w.uuid, async () => {
          this.done.set(await this.api.complete(w.uuid, code, note));
          this.forget(w.uuid);
        }),
      COUNTER_ERRORS,
    );
  }

  async reject(w: QueueItem): Promise<void> {
    await this.page.change(
      () =>
        this.act(w.uuid, async () => {
          await this.api.reject(w.uuid, (this.reasons()[w.uuid] ?? '').trim());
          this.forget(w.uuid);
          this.rejecting.set(null);
        }),
      COUNTER_ERRORS,
    );
  }

  private async read(): Promise<void> {
    const seq = ++this.readSeq;
    let queue;
    try {
      queue = await this.api.queue();
    } catch (e) {
      if (seq !== this.readSeq) return;
      throw e;
    }
    if (seq !== this.readSeq) return;
    this.items.set(queue.items);
    this.more.set(queue.more);
    // Nothing typed is kept for a request that left the queue, and no code for one on hold.
    const here = queue.items.map((w) => w.uuid);
    this.keep(this.codes, queue.items.filter((w) => !w.on_hold).map((w) => w.uuid));
    this.keep(this.notes, here);
    this.keep(this.reasons, here);
  }

  private keep(map: WritableSignal<Record<string, string>>, uuids: string[]): void {
    map.update((all) => Object.fromEntries(Object.entries(all).filter(([uuid]) => uuids.includes(uuid))));
  }

  private drop(map: WritableSignal<Record<string, string>>, uuid: string): void {
    map.update(({ [uuid]: _, ...rest }) => rest);
  }

  private forget(uuid: string): void {
    this.drop(this.codes, uuid);
    this.drop(this.notes, uuid);
    this.drop(this.reasons, uuid);
  }

  /** The queue is read again after a write, and after a refusal that means it is out of date. */
  private async act(uuid: string, write: () => Promise<unknown>): Promise<void> {
    try {
      await write();
    } catch (e) {
      if (e instanceof ApiError && CLOSED_CODES.includes(e.code)) {
        this.drop(this.codes, uuid);
        await this.read().catch(() => undefined);
      }
      throw e;
    }
    await this.read();
  }
}
