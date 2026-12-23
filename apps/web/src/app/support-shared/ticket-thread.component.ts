import { DatePipe } from '@angular/common';
import { Component, computed, input, linkedSignal, output } from '@angular/core';
import { newKey } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { Ticket, TicketStatus } from './support-api';

/** The moves the server's state machine allows; "pending" is for the answering side only. */
const MOVES: Record<TicketStatus, TicketStatus[]> = {
  open: ['pending', 'resolved', 'closed'],
  pending: ['open', 'resolved', 'closed'],
  resolved: ['open', 'closed'],
  closed: [],
};

/** One ticket: its messages, a reply box and the status changes. */
@Component({
  selector: 'app-ticket-thread',
  imports: [DatePipe, TranslatePipe],
  template: `
    <article [attr.data-ticket]="ticket().uuid">
      <h2 data-value>{{ ticket().subject }}</h2>
      <p class="state">{{ 'ticket.status.' + ticket().status | t }}</p>
      @for (m of ticket().messages ?? []; track m.uuid) {
        <section class="msg">
          <p>
            <strong>{{ (m.mine ? 'ticket.you' : 'ticket.author.' + m.author_type) | t }}</strong>
            <time>{{ m.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time>
          </p>
          <p data-value class="body">{{ m.body }}</p>
        </section>
      }
      <ul class="history">
        @for (h of ticket().history ?? []; track $index) {
          <li>
            <time>{{ h.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time>
            {{ 'ticket.status.' + h.to | t }} · {{ 'ticket.author.' + h.actor_type | t }}
          </li>
        }
      </ul>
      @if (ticket().status !== 'closed') {
        <form class="reply" (submit)="$event.preventDefault(); send()" novalidate>
          <label for="reply-body">{{ 'ticket.reply' | t }}</label>
          <textarea id="reply-body" rows="4" maxlength="4000" [value]="text()" (input)="type($any($event.target).value)"></textarea>
          <button type="submit" [disabled]="busy()">{{ 'ticket.send' | t }}</button>
        </form>
      }
      @for (s of moves(); track s) {
        <button type="button" class="secondary" [attr.data-move]="s" [disabled]="busy()" (click)="move.emit(s)">
          {{ 'ticket.move.' + s | t }}
        </button>
      }
    </article>
  `,
  styles: `textarea { display: block; width: 100%; font: inherit; } .body { white-space: pre-wrap; } .msg { border-bottom: 1px solid #ddd; }`,
})
export class TicketThreadComponent {
  readonly ticket = input.required<Ticket>();
  readonly busy = input(false);
  /** True when the reader answers this ticket (shop staff on a customer's ticket). */
  readonly responder = input(false);
  /** Sends a reply; true when it was stored, so the box can be emptied. */
  readonly reply = input.required<(body: string, key: string) => Promise<boolean>>();
  readonly move = output<TicketStatus>();
  /** What is being typed belongs to one ticket: another ticket starts with an empty box. */
  readonly text = linkedSignal({ source: () => this.ticket().uuid, computation: () => '' });
  readonly moves = computed(() => MOVES[this.ticket().status].filter((s) => s !== 'pending' || this.responder()));
  /** The idempotency key belongs to the same ticket as the text. */
  private readonly key = linkedSignal({ source: () => this.ticket().uuid, computation: () => newKey() });

  /** Changed text is a different reply, so it needs a new idempotency key. */
  type(value: string): void {
    this.text.set(value);
    this.key.set(newKey());
  }

  async send(): Promise<void> {
    const body = this.text().trim();
    if (!body || this.busy()) return;
    const uuid = this.ticket().uuid;
    // Another ticket may be on screen by the time the answer arrives: its box is left alone.
    if ((await this.reply()(body, this.key())) && this.ticket().uuid === uuid) this.type('');
  }
}
