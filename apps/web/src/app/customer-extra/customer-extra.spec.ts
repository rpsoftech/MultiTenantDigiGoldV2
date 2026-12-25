import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Type } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiError } from '../api/api-error';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { CustomerAuthService } from '../auth/customer-auth.service';
import { StaffApi } from '../staff/staff-api';
import { StaffAuthService } from '../staff/staff-auth.service';
import { SupportDeskComponent } from '../staff/support-desk.component';
import { supportApi, Ticket } from '../support-shared/support-api';
import { CustomerExtraApi } from './customer-extra-api';
import { InvoicesComponent } from './invoices.component';
import { KycComponent } from './kyc.component';
import { SupportComponent } from './support.component';
import { ApiClient } from '../api/api-client';

const q = <E extends Element = HTMLElement>(el: Element, sel: string) => el.querySelector<E & HTMLElement>(sel)!;
const type = (el: Element, sel: string, v: string) => {
  const i = q<HTMLInputElement>(el, sel);
  i.value = v;
  i.dispatchEvent(new Event('input'));
};
const choose = (el: Element, sel: string, v: string) => {
  const i = q<HTMLSelectElement>(el, sel);
  i.value = v;
  i.dispatchEvent(new Event('change'));
};
const submit = (form: Element) => form.dispatchEvent(new Event('submit'));
/** Subjects, messages and numbers are data: marked, and left out of the translation check. */
const translated = (el: HTMLElement, seen: Set<string>) => {
  const copy = el.cloneNode(true) as HTMLElement;
  copy.querySelectorAll('[data-value]').forEach((n) => n.remove());
  expectAllTranslated(copy, seen);
};

function setup<T>(component: Type<T>, providers: unknown[], signedIn: 'customer' | 'staff' | null) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({ providers: [provideRouter([]), markedTranslation(seen), ...(providers as [])] });
  if (signedIn === 'customer') {
    TestBed.inject(CustomerAuthService).set({
      token_type: 'Bearer', access_token: 'a', access_expires_at: '', refresh_token: 'r', refresh_expires_at: '',
      subject: { type: 'customer', uuid: 'c' },
    });
  }
  if (signedIn === 'staff') {
    TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
  }
  const nav = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const f = TestBed.createComponent(component);
  return { f, el: f.nativeElement as HTMLElement, seen, nav };
}

const PAN = 'ABCDE1234F';
const terms = { version: '2026-12', body_url: 'https://shop.example/terms' };
const attempt = { uuid: 'v1', status: 'verified', pan_masked: 'XXXXXX234F', created_at: '2026-12-01T10:00:00Z' };
const kycApi = <T extends object>(more: T) => ({
  kyc: vi.fn().mockResolvedValue({ tier: 'none' }),
  kycTerms: vi.fn().mockResolvedValue(terms),
  ...more,
});

describe('customer and staff extra routes', () => {
  it('have browser rendered routes before the catch all', () => {
    for (const path of ['kyc', 'profile', 'invoices', 'support', 'admin/support']) {
      expect(routes.findIndex((r) => r.path === path)).toBeGreaterThan(-1);
      expect(routes.findIndex((r) => r.path === path)).toBeLessThan(routes.findIndex((r) => r.path === '**'));
      const at = serverRoutes.findIndex((r) => r.path === path);
      expect(at).toBeGreaterThan(-1);
      expect(at).toBeLessThan(serverRoutes.findIndex((r) => r.path === '**'));
    }
  });

  it('send a signed out visitor to the right sign in, and ask for nothing', async () => {
    const api = { kyc: vi.fn(), invoices: vi.fn(), statements: vi.fn() };
    const client = { call: vi.fn() };
    const screens: [Type<unknown>, string, string][] = [
      [KycComponent, '/login', '/kyc'], [InvoicesComponent, '/login', '/invoices'], [SupportComponent, '/login', '/support'],
      [SupportDeskComponent, '/admin/login', '/admin/support'],
    ];
    for (const [component, login, path] of screens) {
      TestBed.resetTestingModule();
      const { f, nav } = setup(component, [
        { provide: CustomerExtraApi, useValue: api }, { provide: ApiClient, useValue: client },
        { provide: StaffApi, useValue: client },
      ], null);
      await settle(f);
      expect(nav).toHaveBeenCalledWith([login], { queryParams: { return: path } });
    }
    for (const call of [...Object.values(api), client.call]) expect(call).not.toHaveBeenCalled();
  });
});

describe('KycComponent', () => {
  const open = async (api: object) => {
    const s = setup(KycComponent, [{ provide: CustomerExtraApi, useValue: api }], 'customer');
    await settle(s.f);
    return s;
  };

  it.each([
    [404, '⟦error.kycUnavailable⟧'],
    [502, '⟦error.generic⟧'],
  ])('reads a bare %i answer as %s', async (status, message) => {
    const { el } = await open(kycApi({ kyc: vi.fn().mockRejectedValue(new ApiError(status, 'http_error')) }));
    expect(el.textContent).toContain(message);
  });

  it('empties the PAN before the request leaves and shows only the masked value', async () => {
    let release!: (v: unknown) => void;
    const api = kycApi({ verifyKyc: vi.fn(() => new Promise((r) => (release = r))) });
    const { f, el, seen } = await open(api);
    type(el, '#kyc-pan', 'abcde1234f');
    q<HTMLInputElement>(el, '#kyc-consent').click();
    submit(q(el, 'form'));
    await settle(f);
    expect(api.verifyKyc).toHaveBeenCalledWith(PAN, '2026-12', expect.any(String));
    expect(q<HTMLInputElement>(el, '#kyc-pan').value).toBe('');
    expect(el.innerHTML.toUpperCase()).not.toContain(PAN);
    api.kyc.mockResolvedValue({ tier: 'full', pan_masked: 'XXXXXX234F', latest: attempt });
    release(attempt);
    await settle(f);
    await settle(f);
    expect(el.textContent).toContain('XXXXXX234F');
    expect(el.textContent).toContain('⟦kyc.tier.full⟧');
    expect(el.querySelector('form')).toBeNull();
    expect(JSON.stringify(sessionStorage) + el.innerHTML.toUpperCase()).not.toContain(PAN);
    translated(el, seen);
  });

  it('sends nothing without a valid PAN and consent', async () => {
    const api = kycApi({ verifyKyc: vi.fn() });
    const { f, el } = await open(api);
    type(el, '#kyc-pan', 'ABC');
    submit(q(el, 'form'));
    await settle(f);
    expect(el.textContent).toContain('⟦error.invalidPan⟧');
    type(el, '#kyc-pan', PAN);
    submit(q(el, 'form'));
    await settle(f);
    expect(el.textContent).toContain('⟦error.consentNeeded⟧');
    expect(api.verifyKyc).not.toHaveBeenCalled();
  });

  it('says that the name did not match the PAN', async () => {
    const latest = { ...attempt, status: 'failed', failure_code: 'name_mismatch' };
    const { el, seen } = await open(kycApi({ kyc: vi.fn().mockResolvedValue({ tier: 'none', latest }) }));
    expect(el.textContent).toContain('⟦kyc.nameMismatch⟧');
    translated(el, seen);
  });

  it.each([
    [409, 'profile_incomplete', '⟦error.nameBeforeKyc⟧'],
    [429, 'too_many_attempts', '⟦error.kycTooMany⟧'],
  ])('explains a %i %s refusal', async (status, code, message) => {
    const api = kycApi({ verifyKyc: vi.fn().mockRejectedValue(new ApiError(status, code)) });
    const { f, el } = await open(api);
    q<HTMLInputElement>(el, '#kyc-consent').click();
    type(el, '#kyc-pan', PAN);
    submit(q(el, 'form'));
    await settle(f);
    await settle(f);
    expect(el.textContent).toContain(message);
  });

  it('keeps the idempotency key when there was no answer, and changes it after one', async () => {
    const api = kycApi({
      verifyKyc: vi.fn()
        .mockRejectedValueOnce(new ApiError(0, 'network'))
        .mockRejectedValueOnce(new ApiError(409, 'in_progress'))
        .mockResolvedValue(attempt),
    });
    const { f, el } = await open(api);
    q<HTMLInputElement>(el, '#kyc-consent').click();
    for (let i = 0; i < 3; i++) {
      type(el, '#kyc-pan', PAN);
      submit(q(el, 'form'));
      await settle(f);
      await settle(f);
      expect(q<HTMLInputElement>(el, '#kyc-pan').value).toBe('');
      if (i === 1) expect(el.textContent).toContain('⟦error.kycInProgress⟧');
    }
    const keys = api.verifyKyc.mock.calls.map((c) => c[2]);
    expect(keys[1]).toBe(keys[0]);
    expect(keys[2]).not.toBe(keys[1]);
  });
});

describe('InvoicesComponent', () => {
  const totals = { opening_mg: 0, credit_mg: 1000, debit_mg: 0, closing_mg: 1000 };
  const statement = { uuid: 's1', month: '2026-11', gold: totals, silver: totals };
  const invoice = {
    uuid: 'i1', kind: 'invoice', number: 'SHA/2627/000012', transaction_uuid: 't1', issued_at: '2026-12-01T10:00:00Z',
    metal: 'gold', quantity_mg: 1000, total_paise: 700000,
  };

  it('issues from a statement entry and makes a download link', async () => {
    const api = {
      invoices: vi.fn().mockResolvedValue({ items: [invoice] }),
      statements: vi.fn().mockResolvedValue([statement]),
      statement: vi.fn().mockResolvedValue({
        ...statement,
        lines: [{ line_no: 1, occurred_at: invoice.issued_at, transaction_uuid: 't9', type: 'sip_buy', metal: 'gold',
          quantity_mg: 1000, amount_paise: 700000, balance_mg: 1000 }],
      }),
      issueInvoice: vi.fn().mockResolvedValue(invoice),
      issueStatement: vi.fn().mockResolvedValue(statement),
      downloadLink: vi.fn().mockResolvedValue({ url: '/v1/documents/tok', expires_at: '' }),
    };
    const { f, el, seen } = setup(InvoicesComponent, [{ provide: CustomerExtraApi, useValue: api }], 'customer');
    await settle(f);
    await settle(f);
    expect(el.textContent).toContain('₹7,000.00');
    q(el, '[data-statement=s1] .details').click();
    await settle(f);
    q(el, '.line-invoice').click();
    await settle(f);
    expect(api.issueInvoice).toHaveBeenCalledWith('t9');
    q(el, '[data-invoice=i1] .pdf').click();
    await settle(f);
    expect(api.downloadLink).toHaveBeenCalledWith('invoices', 'i1');
    expect(q(el, '[data-invoice=i1] a').getAttribute('href')).toBe('/v1/documents/tok');
    type(el, '#st-month', '2026-11');
    submit(q(el, '.issue-statement'));
    await settle(f);
    expect(api.issueStatement).toHaveBeenCalledWith('2026-11');
    translated(el, seen);
  });

  it('says why an invoice cannot be made', async () => {
    const api = {
      invoices: vi.fn().mockResolvedValue({ items: [] }),
      statements: vi.fn().mockResolvedValue([]),
      issueInvoice: vi.fn().mockRejectedValue(new ApiError(422, 'invoice_not_configured')),
    };
    const { f, el } = setup(InvoicesComponent, [{ provide: CustomerExtraApi, useValue: api }], 'customer');
    await settle(f);
    type(el, '#inv-tx', ' t1 ');
    submit(q(el, '.issue-invoice'));
    await settle(f);
    expect(api.issueInvoice).toHaveBeenCalledWith('t1');
    expect(el.textContent).toContain('⟦error.invoiceNotConfigured⟧');
  });
});

const ticket: Ticket = {
  uuid: 'k1', raised_to: 'tenant', subject: 'Coin', status: 'open', last_activity_at: '2026-12-01T10:00:00Z',
  messages: [{ uuid: 'm1', author_type: 'customer', mine: false, body: 'Where is it', created_at: '2026-12-01T10:00:00Z' }],
  history: [{ to: 'open', actor_type: 'customer', created_at: '2026-12-01T10:00:00Z' }],
};

/** Answers by method and path, and records what was sent. */
function server(refuse: Record<string, ApiError> = {}) {
  const call = vi.fn(async (method: string, path: string, ..._rest: unknown[]) => {
    const failure = refuse[`${method} ${path}`];
    if (failure) throw failure;
    if (method === 'GET' && !path.startsWith('/v1/support/tickets/')) return { items: [ticket] };
    return ticket;
  });
  return { call, sent: (method: string, path: string) => call.mock.calls.filter((c) => c[0] === method && c[1] === path) };
}

describe('SupportComponent', () => {
  it('opens a ticket, replies with a key and closes it', async () => {
    const s = server();
    const { f, el, seen } = setup(SupportComponent, [{ provide: ApiClient, useValue: s }], 'customer');
    await settle(f);
    type(el, '#t-subject', ' Coin ');
    type(el, '#t-body', ' Where ');
    submit(q(el, '.new-ticket'));
    await settle(f);
    const made = s.sent('POST', '/v1/support/tickets')[0]!;
    expect(made[2]).toEqual({ subject: 'Coin', body: 'Where' });
    expect(made[4]).toEqual({ 'Idempotency-Key': expect.any(String) });
    expect(q<HTMLInputElement>(el, '#t-subject').value).toBe('');
    type(el, '#reply-body', 'thanks');
    submit(q(el, '.reply'));
    await settle(f);
    expect(s.sent('POST', '/v1/support/tickets/k1/replies')[0]![2]).toEqual({ body: 'thanks' });
    expect(q<HTMLTextAreaElement>(el, '#reply-body').value).toBe('');
    expect(el.querySelector('[data-move=pending]')).toBeNull();
    q(el, '[data-move=closed]').click();
    await settle(f);
    expect(s.sent('POST', '/v1/support/tickets/k1/status')[0]![2]).toEqual({ status: 'closed' });
    translated(el, seen);
  });

  it('never carries a typed reply over to another ticket', async () => {
    const other = { ...ticket, uuid: 'k2', subject: 'Ring' };
    const s = { call: vi.fn(async (_m: string, path: string) =>
      path === '/v1/support/tickets' ? { items: [ticket, other] } : path.endsWith('k2') ? other : ticket) };
    const { f, el } = setup(SupportComponent, [{ provide: ApiClient, useValue: s }], 'customer');
    await settle(f);
    q(el, '[data-row=k1] .view').click();
    await settle(f);
    type(el, '#reply-body', 'about the coin');
    await settle(f);
    q(el, '[data-row=k2] .view').click();
    await settle(f);
    expect(q<HTMLTextAreaElement>(el, '#reply-body').value).toBe('');
  });

  it('keeps a refused reply and its key for the next try', async () => {
    const path = '/v1/support/tickets/k1/replies';
    const s = server({ [`POST ${path}`]: new ApiError(409, 'ticket_closed') });
    const { f, el } = setup(SupportComponent, [{ provide: ApiClient, useValue: s }], 'customer');
    await settle(f);
    q(el, '.view').click();
    await settle(f);
    type(el, '#reply-body', 'hello');
    submit(q(el, '.reply'));
    await settle(f);
    submit(q(el, '.reply'));
    await settle(f);
    const [one, two] = s.sent('POST', path);
    expect(two![4]).toEqual(one![4]);
    expect(q<HTMLTextAreaElement>(el, '#reply-body').value).toBe('hello');
    expect(el.textContent).toContain('⟦error.ticketClosed⟧');
  });
});

describe('SupportDeskComponent', () => {
  it('filters, marks waiting and escalates with the chosen messages', async () => {
    const s = server();
    const { f, el, seen } = setup(SupportDeskComponent, [{ provide: StaffApi, useValue: s }], 'staff');
    await settle(f);
    choose(el, '#f-scope', 'tenant');
    choose(el, '#f-status', 'open');
    await settle(f);
    expect(s.sent('GET', '/v1/support/tickets?scope=tenant&status=open').length).toBeGreaterThan(0);
    q(el, '.view').click();
    await settle(f);
    q(el, '[data-move=pending]').click();
    await settle(f);
    expect(s.sent('POST', '/v1/support/tickets/k1/status')[0]![2]).toEqual({ status: 'pending' });
    submit(q(el, '.escalate'));
    await settle(f);
    expect(s.sent('POST', '/v1/support/tickets/k1/escalate')).toHaveLength(0);
    type(el, '#e-subject', 'Help');
    type(el, '#e-body', 'Note');
    q<HTMLInputElement>(el, '.copy input').click();
    submit(q(el, '.escalate'));
    await settle(f);
    expect(s.sent('POST', '/v1/support/tickets/k1/escalate')[0]![2])
      .toEqual({ subject: 'Help', body: 'Note', copy_messages: ['m1'] });
    translated(el, seen);
  });

  it('says so when the role may not', async () => {
    const s = server({ 'GET /v1/support/tickets': new ApiError(403, 'forbidden') });
    const { f, el } = setup(SupportDeskComponent, [{ provide: StaffApi, useValue: s }], 'staff');
    await settle(f);
    expect(el.textContent).toContain('⟦error.supportForbidden⟧');
  });
});

/** A request that stays unanswered until the test says so. */
function held<T>() {
  let release!: (v: T) => void;
  const promise = new Promise<T>((r) => (release = r));
  return { promise, release };
}

const ring: Ticket = { ...ticket, uuid: 'k2', subject: 'Ring', messages: [], history: [] };

/** Two tickets. A request for a path in `slow` waits until the test answers it. */
function twoTickets(slow: Record<string, Promise<unknown>> = {}) {
  const call = vi.fn(async (method: string, path: string, ..._rest: unknown[]) => {
    const wait = slow[`${method} ${path}`];
    if (wait) return wait;
    if (method === 'GET' && path === '/v1/support/tickets') return { items: [ticket, ring] };
    return path.includes('/k2') ? ring : ticket;
  });
  return { call, sent: (method: string, path: string) => call.mock.calls.filter((c) => c[0] === method && c[1] === path) };
}

const shown = (el: Element) => el.querySelector('[data-ticket]')?.getAttribute('data-ticket');

describe('an ended session', () => {
  it('goes to the right sign in from every screen', async () => {
    const refused = () => vi.fn().mockRejectedValue(new ApiError(401, 'unauthorized'));
    const api = { kyc: refused(), invoices: refused(), statements: refused() };
    const client = { call: refused() };
    const screens: [Type<unknown>, 'customer' | 'staff', string, string][] = [
      [KycComponent, 'customer', '/login', '/kyc'], [InvoicesComponent, 'customer', '/login', '/invoices'],
      [SupportComponent, 'customer', '/login', '/support'], [SupportDeskComponent, 'staff', '/admin/login', '/admin/support'],
    ];
    for (const [component, who, login, path] of screens) {
      TestBed.resetTestingModule();
      const { f, nav } = setup(component, [
        { provide: CustomerExtraApi, useValue: api }, { provide: ApiClient, useValue: client },
        { provide: StaffApi, useValue: client },
      ], who);
      await settle(f);
      await settle(f);
      expect(nav, path).toHaveBeenCalledWith([login], { queryParams: { return: path } });
    }
  });
});

describe('a second press while the first is on its way', () => {
  it('sends one KYC check', async () => {
    const wait = held<unknown>();
    const api = kycApi({ verifyKyc: vi.fn(() => wait.promise) });
    const { f, el } = setup(KycComponent, [{ provide: CustomerExtraApi, useValue: api }], 'customer');
    await settle(f);
    q<HTMLInputElement>(el, '#kyc-consent').click();
    type(el, '#kyc-pan', PAN);
    submit(q(el, 'form'));
    type(el, '#kyc-pan', PAN);
    submit(q(el, 'form'));
    await settle(f);
    expect(api.verifyKyc).toHaveBeenCalledTimes(1);
    wait.release(attempt);
  });

  it('opens one ticket, for the customer and for the shop', async () => {
    const screens: [Type<unknown>, unknown, 'customer' | 'staff'][] = [
      [SupportComponent, ApiClient, 'customer'], [SupportDeskComponent, StaffApi, 'staff'],
    ];
    for (const [component, token, who] of screens) {
      TestBed.resetTestingModule();
      const wait = held<Ticket>();
      const s = twoTickets({ 'POST /v1/support/tickets': wait.promise });
      const { f, el } = setup(component, [{ provide: token, useValue: s }], who);
      await settle(f);
      type(el, '#t-subject', 'a');
      type(el, '#t-body', 'b');
      submit(q(el, '.new-ticket'));
      submit(q(el, '.new-ticket'));
      await settle(f);
      expect(s.sent('POST', '/v1/support/tickets')).toHaveLength(1);
      wait.release(ticket);
      await settle(f);
    }
  });

  it('loads one invoice and one statement at a time', async () => {
    const wait = held<unknown>();
    const row = { number: 'n', kind: 'invoice', issued_at: '2026-12-01T10:00:00Z', metal: 'gold', quantity_mg: 1, total_paise: 1 };
    const api = {
      invoices: vi.fn().mockResolvedValue({ items: [{ ...row, uuid: 'i1' }, { ...row, uuid: 'i2' }] }),
      statements: vi.fn().mockResolvedValue([]),
      invoice: vi.fn(() => wait.promise),
    };
    const { f, el } = setup(InvoicesComponent, [{ provide: CustomerExtraApi, useValue: api }], 'customer');
    await settle(f);
    await settle(f);
    q(el, '[data-invoice=i1] .details').click();
    await settle(f);
    expect(q<HTMLButtonElement>(el, '[data-invoice=i2] .details').disabled).toBe(true);
    q(el, '[data-invoice=i2] .details').dispatchEvent(new Event('click'));
    expect(api.invoice).toHaveBeenCalledTimes(1);
    wait.release({ ...row, uuid: 'i1', seller: {}, buyer: {}, tax: { taxable_paise: 1, cgst_paise: 0, sgst_paise: 0, igst_paise: 0 } });
    await settle(f);
    expect(q<HTMLButtonElement>(el, '[data-invoice=i2] .details').disabled).toBe(false);
  });
});

describe('a late answer', () => {
  const screens: [string, Type<unknown>, unknown, 'customer' | 'staff'][] = [
    ['customer', SupportComponent, ApiClient, 'customer'], ['shop', SupportDeskComponent, StaffApi, 'staff'],
  ];

  for (const [name, component, token, who] of screens) {
    it(`does not replace the ticket picked later (${name})`, async () => {
      const wait = held<Ticket>();
      const s = twoTickets({ 'GET /v1/support/tickets/k1': wait.promise });
      const { f, el } = setup(component, [{ provide: token, useValue: s }], who);
      await settle(f);
      q(el, '[data-row=k1] .view').click();
      q(el, '[data-row=k2] .view').click();
      await settle(f);
      wait.release(ticket);
      await settle(f);
      expect(shown(el)).toBe('k2');
    });

    it(`to a reply leaves the next ticket and its typing alone (${name})`, async () => {
      const wait = held<Ticket>();
      const s = twoTickets({ 'POST /v1/support/tickets/k1/replies': wait.promise });
      const { f, el } = setup(component, [{ provide: token, useValue: s }], who);
      await settle(f);
      q(el, '[data-row=k1] .view').click();
      await settle(f);
      type(el, '#reply-body', 'about the coin');
      submit(q(el, '.reply'));
      q(el, '[data-row=k2] .view').click();
      await settle(f);
      type(el, '#reply-body', 'about the ring');
      wait.release(ticket);
      await settle(f);
      await settle(f);
      expect(shown(el)).toBe('k2');
      expect(q<HTMLTextAreaElement>(el, '#reply-body').value).toBe('about the ring');
    });
  }

  it('about an older KYC attempt does not replace the newer one', async () => {
    const older = { ...attempt, status: 'pending', pan_masked: 'XXXXXX111A' };
    const newer = { ...attempt, uuid: 'v2', pan_masked: 'XXXXXX222B' };
    const api = kycApi({ kycAttempt: vi.fn().mockResolvedValue(older) });
    api.kyc.mockResolvedValue({ tier: 'none', latest: older });
    const { f, el } = setup(KycComponent, [{ provide: CustomerExtraApi, useValue: api }], 'customer');
    await settle(f);
    api.kyc.mockResolvedValue({ tier: 'none', latest: newer });
    q(el, '.check').click();
    await settle(f);
    expect(el.textContent).toContain('XXXXXX222B');
    expect(el.textContent).not.toContain('XXXXXX111A');
  });
});

describe('SupportDeskComponent forms', () => {
  const open = async (s: { call: unknown }) => {
    const r = setup(SupportDeskComponent, [{ provide: StaffApi, useValue: s }], 'staff');
    await settle(r.f);
    q(r.el, '[data-row=k1] .view').click();
    await settle(r.f);
    return r;
  };
  const value = (el: Element, sel: string) => q<HTMLInputElement>(el, sel).value;

  it('empties the reply and the escalation when another ticket is opened', async () => {
    const { f, el } = await open(twoTickets());
    type(el, '#reply-body', 'r');
    type(el, '#e-subject', 's');
    type(el, '#e-body', 'n');
    q<HTMLInputElement>(el, '.copy input').click();
    await settle(f);
    q(el, '[data-row=k2] .view').click();
    await settle(f);
    expect([value(el, '#reply-body'), value(el, '#e-subject'), value(el, '#e-body')]).toEqual(['', '', '']);
    q(el, '[data-row=k1] .view').click();
    await settle(f);
    expect(q<HTMLInputElement>(el, '.copy input').checked).toBe(false);
  });

  it('never share an idempotency key between escalating and writing to the platform', async () => {
    const esc = '/v1/support/tickets/k1/escalate';
    const s = server({
      [`POST ${esc}`]: new ApiError(0, 'network'),
      'POST /v1/support/tickets': new ApiError(0, 'network'),
    });
    const { f, el } = setup(SupportDeskComponent, [{ provide: StaffApi, useValue: s }], 'staff');
    await settle(f);
    q(el, '.view').click();
    await settle(f);
    type(el, '#e-subject', 's');
    type(el, '#e-body', 'n');
    type(el, '#t-subject', 'a');
    type(el, '#t-body', 'b');
    const send = async (form: string) => {
      submit(q(el, form));
      await settle(f);
      await settle(f);
    };
    await send('.escalate');
    await send('.new-ticket');
    type(el, '#t-body', 'changed');
    await send('.escalate');
    const [one, two] = s.sent('POST', esc).map((c) => c[3]);
    const created = s.sent('POST', '/v1/support/tickets')[0]![3];
    expect(created).not.toEqual(one);
    expect(two).toEqual(one);
  });
});

describe('contract calls', () => {
  it('sends KYC, invoice and support calls with the customer token and idempotency key', async () => {
    sessionStorage.clear();
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    TestBed.inject(CustomerAuthService).set({
      token_type: 'Bearer', access_token: 'a', access_expires_at: '', refresh_token: 'r', refresh_expires_at: '',
      subject: { type: 'customer', uuid: 'c' },
    });
    const api = TestBed.inject(CustomerExtraApi);
    const client = TestBed.inject(ApiClient);
    const support = supportApi((m, p, b, h) => client.call(m, p, b, true, h));
    const http = TestBed.inject(HttpTestingController);
    const calls: [() => Promise<unknown>, string, string, unknown, string?][] = [
      [() => api.kyc(), 'GET', '/v1/kyc', null],
      [() => api.kycTerms(), 'GET', '/v1/kyc/terms', null],
      [() => api.verifyKyc(PAN, 'v', 'key-kyc-1'), 'POST', '/v1/kyc/verifications',
        { pan: PAN, terms_version: 'v', consent: true }, 'key-kyc-1'],
      [() => api.kycAttempt('v1'), 'GET', '/v1/kyc/verifications/v1', null],
      [() => api.invoices(), 'GET', '/v1/invoices', null],
      [() => api.invoices('c d'), 'GET', '/v1/invoices?cursor=c%20d', null],
      [() => api.invoice('i1'), 'GET', '/v1/invoices/i1', null],
      [() => api.issueInvoice('t1'), 'POST', '/v1/invoices', { transaction_uuid: 't1' }],
      [() => api.statements(), 'GET', '/v1/statements', null],
      [() => api.statement('s1'), 'GET', '/v1/statements/s1', null],
      [() => api.issueStatement('2026-11'), 'POST', '/v1/statements', { month: '2026-11' }],
      [() => api.downloadLink('statements', 's1'), 'POST', '/v1/statements/s1/download-link', {}],
      [() => support.list({ status: 'open', after: 'k0' }), 'GET', '/v1/support/tickets?status=open&after=k0', null],
      [() => support.get('k1'), 'GET', '/v1/support/tickets/k1', null],
      [() => support.create('s', 'b', 'key-new-1'), 'POST', '/v1/support/tickets', { subject: 's', body: 'b' }, 'key-new-1'],
      [() => support.reply('k1', 'b', 'key-rep-1'), 'POST', '/v1/support/tickets/k1/replies', { body: 'b' }, 'key-rep-1'],
      [() => support.move('k1', 'closed'), 'POST', '/v1/support/tickets/k1/status', { status: 'closed' }],
      [() => support.escalate('k1', { subject: 's', body: 'b', copy_messages: [] }, 'key-esc-1'), 'POST',
        '/v1/support/tickets/k1/escalate', { subject: 's', body: 'b', copy_messages: [] }, 'key-esc-1'],
    ];
    for (const [call, method, url, body, key] of calls) {
      const done = call();
      const req = http.expectOne(url);
      expect(req.request.method, url).toBe(method);
      expect(req.request.body ?? null, url).toEqual(body);
      expect(req.request.headers.get('Authorization')).toBe('Bearer a');
      expect(req.request.headers.get('Idempotency-Key'), url).toBe(key ?? null);
      req.flush({ items: [] });
      await done;
    }
    http.verify();
  });
});
