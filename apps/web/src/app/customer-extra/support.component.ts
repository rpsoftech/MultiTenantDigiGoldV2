import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { ApiClient } from '../api/api-client';
import { newKey } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { SUPPORT_ERRORS, supportApi, Ticket, TicketStatus } from '../support-shared/support-api';
import { TicketThreadComponent } from '../support-shared/ticket-thread.component';
import { CustomerLinksComponent } from './customer-links.component';
import { customerScreen } from './customer-screen';

/** The customer's tickets to the shop. */
@Component({
  selector: 'app-support',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, CustomerLinksComponent, TicketThreadComponent],
  template: `
    <main class="cs">
      <app-customer-links />
      <h1>{{ 'support.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      <form class="new-ticket" (submit)="$event.preventDefault(); create()" novalidate>
        <label for="t-subject">{{ 'ticket.subject' | t }}</label>
        <input id="t-subject" maxlength="120" autocomplete="off" [value]="subject()" (input)="edit(subject, $any($event.target).value)" />
        <label for="t-body">{{ 'ticket.message' | t }}</label>
        <textarea id="t-body" rows="4" maxlength="4000" [value]="body()" (input)="edit(body, $any($event.target).value)"></textarea>
        <button type="submit" [disabled]="page.busy()">{{ 'support.open' | t }}</button>
      </form>
      @if (ticket(); as tk) {
        <app-ticket-thread [ticket]="tk" [busy]="page.busy()" [reply]="reply" (move)="move($event)" />
      }
      @if (tickets(); as list) {
        @if (!list.length) {
          <p>{{ 'support.empty' | t }}</p>
        }
        <ul>
          @for (x of list; track x.uuid) {
            <li [attr.data-row]="x.uuid">
              <button type="button" class="view" (click)="view(x.uuid)"><span data-value>{{ x.subject }}</span></button>
              {{ 'ticket.status.' + x.status | t }} · <time>{{ x.last_activity_at | date: 'd MMM y, HH:mm' : '+0530' }}</time>
            </li>
          }
        </ul>
        @if (next()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'common.more' | t }}</button>
        }
      }
    </main>
  `,
  styles: `textarea { display: block; width: 100%; font: inherit; }`,
})
export class SupportComponent {
  readonly tickets = signal<Ticket[] | null>(null);
  readonly next = signal<string | null>(null);
  readonly ticket = signal<Ticket | null>(null);
  readonly subject = signal('');
  readonly body = signal('');
  readonly page = customerScreen('/support');
  private readonly client = inject(ApiClient);
  private readonly api = supportApi((method, path, body, headers) => this.client.call(method, path, body, true, headers));
  private key = newKey();
  private picked = 0;

  constructor() {
    if (this.page.open()) void this.page.attempt(() => this.load(), SUPPORT_ERRORS);
  }

  private async load(): Promise<void> {
    const r = await this.api.list();
    this.tickets.set(r.items);
    this.next.set(r.next ?? null);
  }

  async more(): Promise<void> {
    const after = this.next();
    if (!after) return;
    await this.page.change(async () => {
      const r = await this.api.list({ after });
      this.tickets.update((l) => [...(l ?? []), ...r.items]);
      this.next.set(r.next ?? null);
    }, SUPPORT_ERRORS);
  }

  /** Changed text is a different ticket, so it needs a new idempotency key. */
  edit(field: typeof this.subject, value: string): void {
    field.set(value);
    this.key = newKey();
  }

  async create(): Promise<void> {
    const subject = this.subject().trim();
    const body = this.body().trim();
    if (!subject || !body) return this.page.error.set('error.requiredFields');
    await this.page.change(async () => {
      await this.showUnlessMoved(this.api.create(subject, body, this.key));
      this.subject.set('');
      this.body.set('');
      this.key = newKey();
      await this.load();
    }, SUPPORT_ERRORS);
  }

  /** Only the ticket picked last is shown: a slower, earlier answer is dropped. */
  async view(uuid: string): Promise<void> {
    const mine = ++this.picked;
    await this.page.attempt(async () => {
      const t = await this.api.get(uuid);
      if (mine === this.picked) this.ticket.set(t);
    }, SUPPORT_ERRORS);
  }

  /** Shows the answer to a change, unless another ticket was picked while it was on its way. */
  private async showUnlessMoved(request: Promise<Ticket>): Promise<void> {
    const mine = this.picked;
    const t = await request;
    if (mine === this.picked) this.ticket.set(t);
  }

  readonly reply = async (body: string, key: string): Promise<boolean> => {
    let stored = false;
    await this.page.change(async () => {
      await this.showUnlessMoved(this.api.reply(this.ticket()!.uuid, body, key));
      stored = true;
      await this.load();
    }, SUPPORT_ERRORS);
    return stored;
  };

  async move(status: TicketStatus): Promise<void> {
    await this.page.change(async () => {
      await this.showUnlessMoved(this.api.move(this.ticket()!.uuid, status));
      await this.load();
    }, SUPPORT_ERRORS);
  }
}
