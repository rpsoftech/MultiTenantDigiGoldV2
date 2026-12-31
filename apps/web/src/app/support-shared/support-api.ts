/** Support tickets of `api/openapi.yaml`, the same routes for a customer and for shop staff. */
export type TicketStatus = 'open' | 'pending' | 'resolved' | 'closed';

export interface TicketMessage {
  uuid: string;
  author_type: 'customer' | 'tenant_staff' | 'platform_support';
  mine: boolean;
  body: string;
  copied?: boolean;
  created_at: string;
}

export interface Ticket {
  uuid: string;
  raised_to: 'tenant' | 'platform';
  subject: string;
  status: TicketStatus;
  last_activity_at: string;
  customer_uuid?: string;
  escalated_to?: string;
  messages?: TicketMessage[];
  history?: { from?: TicketStatus; to: TicketStatus; actor_type: string; created_at: string }[];
}

export interface TicketList {
  items: Ticket[];
  next?: string;
}

export type Caller = <T>(method: string, path: string, body?: unknown, headers?: Record<string, string>) => Promise<T>;

const one = (uuid: string) => `/v1/support/tickets/${encodeURIComponent(uuid)}`;
const idempotent = (key: string) => ({ 'Idempotency-Key': key });

export function supportApi(call: Caller) {
  return {
    list(filter: { status?: string; scope?: string; after?: string } = {}): Promise<TicketList> {
      const q = new URLSearchParams(Object.entries(filter).filter((e): e is [string, string] => !!e[1])).toString();
      return call('GET', `/v1/support/tickets${q ? `?${q}` : ''}`);
    },
    get: (uuid: string) => call<Ticket>('GET', one(uuid)),
    create: (subject: string, body: string, key: string) =>
      call<Ticket>('POST', '/v1/support/tickets', { subject, body }, idempotent(key)),
    reply: (uuid: string, body: string, key: string) => call<Ticket>('POST', `${one(uuid)}/replies`, { body }, idempotent(key)),
    move: (uuid: string, status: TicketStatus) => call<Ticket>('POST', `${one(uuid)}/status`, { status }),
    escalate: (uuid: string, req: { subject: string; body: string; copy_messages: string[] }, key: string) =>
      call<Ticket>('POST', `${one(uuid)}/escalate`, req, idempotent(key)),
  };
}

export const SUPPORT_ERRORS = {
  bad_request: 'error.invalidTicket',
  not_found: 'error.notFoundHere',
  forbidden: 'error.supportForbidden',
  ticket_closed: 'error.ticketClosed',
  illegal_transition: 'error.illegalTransition',
  reopen_window_passed: 'error.reopenWindow',
  already_escalated: 'error.alreadyEscalated',
  too_large: 'error.invalidTicket',
};
