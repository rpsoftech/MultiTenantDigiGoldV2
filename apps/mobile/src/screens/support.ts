import { ApiError } from '../api';
import { button, element, field, form } from '../dom';
import { when } from '../format';
import { t } from '../i18n';
import { Context, fail, fill, list, notice, paged, screen, unsettled, View } from './context';

interface Message {
  author_type: string;
  mine: boolean;
  body: string;
  created_at: string;
}

interface Ticket {
  uuid: string;
  subject: string;
  status: string;
  last_activity_at: string;
  messages?: Message[];
}

const REFUSALS: Record<string, string> = {
  bad_request: 'error.invalidTicket',
  too_large: 'error.invalidTicket',
  ticket_closed: 'error.ticketClosed',
  reopen_window_passed: 'error.reopenWindow',
  not_found: 'error.notFoundHere',
  idempotency_key_reused: 'error.sendAgain',
};

function explain(context: Context, into: HTMLElement, error: unknown): void {
  const key = error instanceof ApiError ? REFUSALS[error.code] : undefined;
  if (key) into.textContent = t(key);
  else fail(context, into, error);
}

function textArea(doc: Document, labelKey: string) {
  const input = element(doc, 'textarea');
  input.name = 'message';
  input.rows = 4;
  input.maxLength = 4000;
  return { input, label: element(doc, 'label', t(labelKey), [input]) };
}

/** The customer's tickets to the shop: open one, read it, reply. */
export const support: View = (context) => {
  const { doc, api } = context;
  const body = element(doc, 'div');

  const showList = () => {
    context.deeper(null);
    const rows = element(doc, 'div');
    body.replaceChildren(newTicket(context, showTicket), element(doc, 'h3', t('support.mine')), rows);
    void fill(context, rows, () => paged(context, (cursor) => page(context, cursor, open), 'support.empty'));
  };
  const detail = () => {
    context.deeper(showList);
    const into = element(doc, 'div');
    body.replaceChildren(button(doc, t('support.back'), showList), into);
    return into;
  };
  const showTicket = (ticket: Ticket) => thread(context, detail(), ticket);
  const open = (uuid: string) => {
    const into = detail();
    void fill(context, into, async () => {
      const ticket = (await api.authed(`/v1/support/tickets/${encodeURIComponent(uuid)}`)) as Ticket;
      if (typeof ticket?.subject !== 'string') throw new ApiError(0, 'bad_answer');
      const made = element(doc, 'div');
      thread(context, made, ticket);
      return [made];
    });
  };

  showList();
  return screen(doc, 'support.title', [body]);
};

async function page(context: Context, after: string, show: (uuid: string) => void): Promise<{ rows: HTMLElement[]; next: string }> {
  const { doc, api } = context;
  const answer = await api.authed(`/v1/support/tickets${after ? `?after=${encodeURIComponent(after)}` : ''}`);
  const rows = list<Ticket>(answer, 'items').map((ticket) =>
    element(doc, 'li', undefined, [
      button(doc, ticket.subject, () => show(ticket.uuid)),
      element(doc, 'p', `${t(`ticket.status.${ticket.status}`)} · ${when(ticket.last_activity_at)}`),
    ]),
  );
  const next = (answer as { next?: unknown }).next;
  return { rows, next: typeof next === 'string' ? next : '' };
}

function newTicket(context: Context, show: (ticket: Ticket) => void): HTMLElement {
  const { doc, api, intents } = context;
  const subject = field(doc, 'subject', 'ticket.subject', { maxlength: '120', autocomplete: 'off' });
  const text = textArea(doc, 'ticket.message');
  const line = notice(doc);
  const entry = form(doc, [subject.label, text.label], t('support.open'), async () => {
    line.textContent = '';
    const request = { subject: subject.input.value.trim(), body: text.input.value.trim() };
    if (!request.subject || !request.body) {
      line.textContent = t('error.requiredFields');
      return;
    }
    try {
      const ticket = (await api.authed('/v1/support/tickets', {
        method: 'POST',
        body: request,
        key: intents.ticket.keyFor(request),
      })) as Ticket;
      intents.ticket.done();
      // The customer may have left while it was on its way.
      if (entry.isConnected) show(ticket);
    } catch (error) {
      if (!unsettled(error)) intents.ticket.done();
      explain(context, line, error);
    }
  });
  return element(doc, 'div', undefined, [entry, line]);
}

function thread(context: Context, into: HTMLElement, ticket: Ticket): void {
  const { doc, api, intents } = context;
  const messages = (ticket.messages ?? []).map((m) =>
    element(doc, 'li', undefined, [
      element(doc, 'strong', t(m.mine ? 'ticket.you' : `ticket.author.${m.author_type}`)),
      element(doc, 'span', ` ${when(m.created_at)}`),
      Object.assign(element(doc, 'p', m.body), { className: 'body' }),
    ]),
  );
  const nodes: Node[] = [
    element(doc, 'h3', ticket.subject),
    element(doc, 'p', t(`ticket.status.${ticket.status}`)),
    element(doc, 'ul', undefined, messages),
  ];
  if (ticket.status !== 'closed') {
    const text = textArea(doc, 'ticket.reply');
    const line = notice(doc);
    const entry = form(doc, [text.label], t('ticket.send'), async () => {
      line.textContent = '';
      const reply = text.input.value.trim();
      if (!reply) return;
      try {
        const updated = (await api.authed(`/v1/support/tickets/${encodeURIComponent(ticket.uuid)}/replies`, {
          method: 'POST',
          body: { body: reply },
          key: intents.reply.keyFor([ticket.uuid, reply]),
        })) as Ticket;
        intents.reply.done();
        thread(context, into, updated);
      } catch (error) {
        if (!unsettled(error)) intents.reply.done();
        explain(context, line, error);
      }
    });
    nodes.push(entry, line);
  }
  into.replaceChildren(...nodes);
}
