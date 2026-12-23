import { DatePipe } from '@angular/common';
import { Component, effect, inject, input, signal, untracked } from '@angular/core';
import { newKey } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { PlatformApi } from './platform-api';
import { PlatformNavComponent } from './platform-nav.component';
import { platformPage } from './platform-page';
import { PlatformTicket, TicketStatus } from './types';

const KEYS = {
  ticket_closed: 'error.platformTicketClosed',
  illegal_transition: 'error.platformTransition',
  reopen_window_passed: 'error.platformReopen',
  rate_limited: 'error.rateLimited',
};

/** Tickets that shops raised to the platform. */
@Component({
  selector: 'app-platform-tickets',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, PlatformNavComponent],
  template: `
    <main class="cs">
      <app-platform-nav />
      <h1>{{ 'platform.tickets.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      <label for="tk-status">{{ 'platform.tenants.status' | t }}</label>
      <select id="tk-status" (change)="status.set($any($event.target).value); load()">
        <option value="">{{ 'platform.tickets.all' | t }}</option>
        @for (s of statuses; track s) {
          <option [value]="s" [selected]="status() === s">{{ 'platform.ticket.' + s | t }}</option>
        }
      </select>

      @if (ticket(); as tk) {
        <section class="thread">
          <h2 data-value>{{ tk.subject }}</h2>
          <p>{{ 'platform.ticket.' + tk.status | t }} · <span data-value>{{ tk.tenant_uuid }}</span></p>
          @for (m of tk.messages ?? []; track m.uuid) {
            <article>
              <p>{{ 'platform.author.' + m.author_type | t }} · <time>{{ m.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></p>
              <p data-value>{{ m.body }}</p>
            </article>
          }
          <form class="reply" (submit)="$event.preventDefault(); reply()" novalidate>
            <label for="tk-body">{{ 'platform.tickets.reply' | t }}</label>
            <textarea id="tk-body" rows="4" maxlength="4000" [value]="body()" (input)="edit($any($event.target).value)"></textarea>
            <button type="submit" [disabled]="page.busy()">{{ 'platform.tickets.send' | t }}</button>
          </form>
          @for (s of statuses; track s) {
            @if (s !== tk.status) {
              <button type="button" class="secondary" [attr.data-move]="s" [disabled]="page.busy()" (click)="move(s)">
                {{ 'platform.move.' + s | t }}
              </button>
            }
          }
        </section>
      }

      @if (tickets(); as list) {
        @if (!list.length) {
          <p>{{ 'platform.empty' | t }}</p>
        }
        <ul>
          @for (x of list; track x.uuid) {
            <li [attr.data-row]="x.uuid">
              <button type="button" class="view" (click)="view(x.uuid)"><span data-value>{{ x.subject }}</span></button>
              {{ 'platform.ticket.' + x.status | t }} · <time>{{ x.last_activity_at | date: 'd MMM y, HH:mm' : '+0530' }}</time>
            </li>
          }
        </ul>
        @if (next()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'platform.more' | t }}</button>
        }
      }
    </main>
  `,
  styles: `main.cs { max-width: 48rem; } textarea { display: block; width: 100%; font: inherit; }`,
})
export class TicketsComponent {
  /** Optional `?tenant=` from the tenant screen. */
  readonly tenant = input<string | undefined>('');
  readonly statuses: TicketStatus[] = ['open', 'pending', 'resolved', 'closed'];
  readonly status = signal('');
  readonly tickets = signal<PlatformTicket[] | null>(null);
  readonly next = signal('');
  readonly ticket = signal<PlatformTicket | null>(null);
  readonly body = signal('');
  readonly page = platformPage();
  private readonly api = inject(PlatformApi);
  private key = newKey();
  private listed = 0;
  private viewed = 0;

  constructor() {
    // The router keeps this component when only `?tenant=` changes.
    effect(() => {
      this.tenant();
      untracked(() => {
        this.viewed++;
        this.ticket.set(null);
        this.edit('');
        if (this.page.open()) void this.load();
      });
    });
  }

  async load(): Promise<void> {
    this.tickets.set(null);
    this.next.set('');
    await this.page.attempt(() => this.refresh(), KEYS);
  }

  async more(): Promise<void> {
    await this.page.change(async () => {
      const mine = this.listed;
      const r = await this.api.tickets({ ...this.filter(), after: this.next() });
      if (mine !== this.listed) return;
      this.tickets.update((l) => [...(l ?? []), ...r.items]);
      this.next.set(r.next ?? '');
    }, KEYS);
  }

  async view(uuid: string): Promise<void> {
    const mine = ++this.viewed;
    await this.page.attempt(async () => {
      const t = await this.api.ticket(uuid);
      // Only the ticket chosen last is shown.
      if (mine !== this.viewed) return;
      if (this.ticket()?.uuid !== t.uuid) this.edit('');
      this.ticket.set(t);
    }, KEYS);
  }

  /** Changed text is a different reply, so it needs a new idempotency key. */
  edit(value: string): void {
    this.body.set(value);
    this.key = newKey();
  }

  async reply(): Promise<void> {
    const ticket = this.ticket();
    const body = this.body().trim();
    if (!ticket) return;
    if (!body) return this.page.error.set('error.requiredFields');
    const mine = this.viewed;
    await this.page.change(async () => {
      const t = await this.api.replyTicket(ticket.uuid, body, this.key);
      if (mine === this.viewed) {
        this.ticket.set(t);
        this.edit('');
      }
      await this.refresh();
    }, KEYS);
  }

  async move(status: TicketStatus): Promise<void> {
    const ticket = this.ticket();
    if (!ticket) return;
    const mine = this.viewed;
    await this.page.change(async () => {
      const t = await this.api.moveTicket(ticket.uuid, status);
      if (mine === this.viewed) this.ticket.set(t);
      await this.refresh();
    }, KEYS);
  }

  private filter() {
    return { status: this.status(), tenant: this.tenant() ?? '', after: '' };
  }

  /** Only the answer for the filter chosen last is shown. */
  private async refresh(): Promise<void> {
    const mine = ++this.listed;
    const r = await this.api.tickets(this.filter());
    if (mine !== this.listed) return;
    this.tickets.set(r.items);
    this.next.set(r.next ?? '');
  }
}
