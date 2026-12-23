import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { newKey } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { SUPPORT_ERRORS, supportApi, Ticket, TicketStatus } from '../support-shared/support-api';
import { TicketThreadComponent } from '../support-shared/ticket-thread.component';
import { StaffApi } from './staff-api';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

/** The server copies at most this many messages into an escalation. */
const MAX_COPIED = 10;

/** Shop staff answer their customers' tickets, write to the platform and escalate. The server decides who may. */
@Component({
  selector: 'app-support-desk',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent, TicketThreadComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'desk.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />

      <label for="f-scope">{{ 'desk.scope' | t }}</label>
      <select id="f-scope" (change)="scope.set($any($event.target).value); load()">
        <option value="" [selected]="scope() === ''">{{ 'desk.scope.default' | t }}</option>
        <option value="tenant" [selected]="scope() === 'tenant'">{{ 'desk.scope.tenant' | t }}</option>
        <option value="platform" [selected]="scope() === 'platform'">{{ 'desk.scope.platform' | t }}</option>
      </select>
      <label for="f-status">{{ 'desk.status' | t }}</label>
      <select id="f-status" (change)="status.set($any($event.target).value); load()">
        <option value="">{{ 'desk.status.all' | t }}</option>
        @for (s of statuses; track s) {
          <option [value]="s" [selected]="status() === s">{{ 'ticket.status.' + s | t }}</option>
        }
      </select>

      @if (ticket(); as tk) {
        <app-ticket-thread [ticket]="tk" [responder]="tk.raised_to === 'tenant'" [busy]="page.busy()" [reply]="reply" (move)="move($event)" />
        @if (tk.raised_to === 'tenant') {
          @if (tk.escalated_to) {
            <p class="escalated">{{ 'desk.escalated' | t }}</p>
          } @else {
            <form class="escalate" (submit)="$event.preventDefault(); escalate()" novalidate>
              <h3>{{ 'desk.escalate' | t }}</h3>
              <label for="e-subject">{{ 'ticket.subject' | t }}</label>
              <input id="e-subject" maxlength="120" autocomplete="off" [value]="escSubject()" (input)="editEscalation(escSubject, $any($event.target).value)" />
              <label for="e-body">{{ 'desk.note' | t }}</label>
              <textarea id="e-body" rows="3" maxlength="4000" [value]="escBody()" (input)="editEscalation(escBody, $any($event.target).value)"></textarea>
              <fieldset>
                <legend>{{ 'desk.copy' | t }}</legend>
                @for (m of tk.messages ?? []; track m.uuid) {
                  <label class="copy">
                    <input type="checkbox" [value]="m.uuid" [checked]="copied().includes(m.uuid)" (change)="toggle(m.uuid)" />
                    <span data-value>{{ m.body.slice(0, 80) }}</span>
                  </label>
                }
              </fieldset>
              <button type="submit" [disabled]="page.busy()">{{ 'desk.escalate' | t }}</button>
            </form>
          }
        }
      }

      @if (tickets(); as list) {
        @if (!list.length) {
          <p>{{ 'support.empty' | t }}</p>
        }
        <ul>
          @for (x of list; track x.uuid) {
            <li [attr.data-row]="x.uuid">
              <button type="button" class="view" (click)="view(x.uuid)"><span data-value>{{ x.subject }}</span></button>
              {{ 'ticket.status.' + x.status | t }} · {{ 'desk.scope.' + x.raised_to | t }} ·
              <time>{{ x.last_activity_at | date: 'd MMM y, HH:mm' : '+0530' }}</time>
            </li>
          }
        </ul>
        @if (next()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'common.more' | t }}</button>
        }
      }

      <form class="new-ticket" (submit)="$event.preventDefault(); create()" novalidate>
        <h2>{{ 'desk.writePlatform' | t }}</h2>
        <label for="t-subject">{{ 'ticket.subject' | t }}</label>
        <input id="t-subject" maxlength="120" autocomplete="off" [value]="subject()" (input)="editNew(subject, $any($event.target).value)" />
        <label for="t-body">{{ 'ticket.message' | t }}</label>
        <textarea id="t-body" rows="4" maxlength="4000" [value]="body()" (input)="editNew(body, $any($event.target).value)"></textarea>
        <button type="submit" [disabled]="page.busy()">{{ 'support.open' | t }}</button>
      </form>
    </main>
  `,
  styles: `textarea { display: block; width: 100%; font: inherit; } .copy { font-weight: 400; } .copy input { display: inline; width: auto; margin-right: 0.5rem; }`,
})
export class SupportDeskComponent {
  readonly statuses: TicketStatus[] = ['open', 'pending', 'resolved', 'closed'];
  readonly scope = signal('');
  readonly status = signal('');
  readonly tickets = signal<Ticket[] | null>(null);
  readonly next = signal<string | null>(null);
  readonly ticket = signal<Ticket | null>(null);
  readonly subject = signal('');
  readonly body = signal('');
  readonly escSubject = signal('');
  readonly escBody = signal('');
  readonly copied = signal<string[]>([]);
  readonly page = staffPage('/admin/support');
  private readonly staff = inject(StaffApi);
  private readonly api = supportApi((method, path, body, headers) => this.staff.call(method, path, body, headers));
  private createKey = newKey();
  private escalateKey = newKey();
  private listed = 0;
  private picked = 0;

  constructor() {
    if (this.page.open()) void this.load();
  }

  private filter() {
    return { scope: this.scope(), status: this.status() };
  }

  /** Only the answer for the filter chosen last is shown. */
  private async refresh(): Promise<void> {
    const mine = ++this.listed;
    const r = await this.api.list(this.filter());
    if (mine !== this.listed) return;
    this.tickets.set(r.items);
    this.next.set(r.next ?? null);
  }

  async load(): Promise<void> {
    this.tickets.set(null);
    this.next.set(null);
    await this.page.attempt(() => this.refresh(), SUPPORT_ERRORS);
  }

  async more(): Promise<void> {
    const after = this.next();
    if (!after) return;
    await this.page.change(async () => {
      const mine = this.listed;
      const r = await this.api.list({ ...this.filter(), after });
      if (mine !== this.listed) return;
      this.tickets.update((l) => [...(l ?? []), ...r.items]);
      this.next.set(r.next ?? null);
    }, SUPPORT_ERRORS);
  }

  /** Changed text is a different request, so it needs a new idempotency key. Each form has its own. */
  editNew(field: typeof this.subject, value: string): void {
    field.set(value);
    this.createKey = newKey();
  }

  editEscalation(field: typeof this.subject, value: string): void {
    field.set(value);
    this.escalateKey = newKey();
  }

  private show(t: Ticket): void {
    if (this.ticket()?.uuid !== t.uuid) {
      this.escSubject.set('');
      this.escBody.set('');
      this.copied.set([]);
      this.escalateKey = newKey();
    }
    this.ticket.set(t);
  }

  /** Only the ticket picked last is shown: a slower, earlier answer is dropped. */
  async view(uuid: string): Promise<void> {
    const mine = ++this.picked;
    await this.page.attempt(async () => {
      const t = await this.api.get(uuid);
      if (mine === this.picked) this.show(t);
    }, SUPPORT_ERRORS);
  }

  /** Shows the answer to a change, unless another ticket was picked while it was on its way. */
  private async showUnlessMoved(request: Promise<Ticket>): Promise<void> {
    const mine = this.picked;
    const t = await request;
    if (mine === this.picked) this.show(t);
  }

  async create(): Promise<void> {
    const subject = this.subject().trim();
    const body = this.body().trim();
    if (!subject || !body) return this.page.error.set('error.requiredFields');
    await this.change(async () => {
      await this.showUnlessMoved(this.api.create(subject, body, this.createKey));
      this.subject.set('');
      this.body.set('');
      this.createKey = newKey();
    });
  }

  readonly reply = (body: string, key: string): Promise<boolean> =>
    this.change(() => this.showUnlessMoved(this.api.reply(this.ticket()!.uuid, body, key)));

  async move(status: TicketStatus): Promise<void> {
    await this.change(() => this.showUnlessMoved(this.api.move(this.ticket()!.uuid, status)));
  }

  toggle(uuid: string): void {
    this.copied.update((all) => (all.includes(uuid) ? all.filter((u) => u !== uuid) : [...all, uuid]));
    this.escalateKey = newKey();
  }

  async escalate(): Promise<void> {
    const ticket = this.ticket();
    const subject = this.escSubject().trim();
    const body = this.escBody().trim();
    if (!ticket) return;
    if (!subject || !body) return this.page.error.set('error.requiredFields');
    if (this.copied().length > MAX_COPIED) return this.page.error.set('error.tooManyCopied');
    await this.change(async () => {
      const mine = this.picked;
      await this.api.escalate(ticket.uuid, { subject, body, copy_messages: this.copied() }, this.escalateKey);
      const t = await this.api.get(ticket.uuid);
      if (mine === this.picked) this.show(t);
    });
  }

  /** A change, then the list again. True when the change itself was stored. */
  private async change(fn: () => Promise<void>): Promise<boolean> {
    if (this.page.busy()) return false;
    let stored = false;
    await this.page.change(async () => {
      await fn();
      stored = true;
      await this.refresh();
    }, SUPPORT_ERRORS);
    return stored;
  }
}
