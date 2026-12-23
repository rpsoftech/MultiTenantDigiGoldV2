import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Type } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { API_BASE_URL } from '../api/api-client';
import { ApiError } from '../api/api-error';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { EN } from '../i18n/en';
import { InvoiceSettingsComponent } from './invoice-settings.component';
import { InvoicesApi } from './invoices-api';
import { Invoice, Report } from './invoices-types';
import { InvoicesComponent } from './invoices.component';
import { ReconciliationComponent } from './reconciliation.component';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

const session = () =>
  TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });

function setup<T>(component: Type<T>, api: object) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [
      provideRouter([]), { provide: InvoicesApi, useValue: api }, { provide: StaffApi, useValue: {} },
      markedTranslation(seen),
    ],
  });
  session();
  const nav = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const f = TestBed.createComponent(component);
  return { f, el: f.nativeElement as HTMLElement, seen, nav };
}

const q = <E extends Element = HTMLElement>(el: Element, sel: string) => el.querySelector<E & HTMLElement>(sel)!;
const type = (el: Element, sel: string, v: string) => {
  const i = q<HTMLInputElement>(el, sel);
  i.value = v;
  i.dispatchEvent(new Event('input'));
};
const submit = (el: Element) => q(el, 'form').dispatchEvent(new Event('submit', { cancelable: true }));
/** Numbers, names and ids are the shop's own data: they are marked, and left out of the translation check. */
const translated = (el: HTMLElement, seen: Set<string>) => {
  const copy = el.cloneNode(true) as HTMLElement;
  copy.querySelectorAll('[data-value]').forEach((n) => n.remove());
  expectAllTranslated(copy, seen);
};

const invoice: Invoice = {
  uuid: 'i1', kind: 'invoice', number: 'ABC/2627/000012', fiscal_year: '2627', transaction_uuid: 't1',
  issued_at: '2026-12-01T10:00:00Z', supply_at: '2026-12-01T09:00:00Z',
  seller: { name: 'Shop', gstin: '24ABCDE1234F1Z5', address: 'Road' }, buyer: { name: 'Asha' }, metal: 'gold', hsn_code: '7108',
  quantity_mg: 1500, rate_paise_g: 650000, gross_paise: 975000, discount_paise: 0, total_paise: 975000,
  tax: { gst_bps: 300, taxable_paise: 946602, cgst_paise: 14199, sgst_paise: 14199, igst_paise: 0 },
};
const note: Invoice = { ...invoice, uuid: 'c1', kind: 'credit_note', number: 'ABCC/2627/000001', original_number: invoice.number };

const report: Report = {
  uuid: 'r1', business_date: '2026-12-01', version: 2, is_current: true, status: 'completed', gateway_check: 'checked',
  vendor_check: 'not_available', window_start: '2026-11-30T18:30:00Z', window_end: '2026-12-01T18:30:00Z',
  generated_at: '2026-12-02T01:00:00Z',
  summary: {
    gateway_payments: 3, recorded_payments: 3, ledger_credits: 2, gateway_captured_paise: 500000, ledger_credited_paise: 400000,
    ledger_credited_gold_mg: 615, ledger_credited_silver_mg: 0, finding_count: 2, critical_count: 1,
  },
};
const detail: Report = {
  ...report,
  findings: [
    { uuid: 'f1', type: 'missing_credit', severity: 'high', provider: 'razorpay', provider_payment_id: 'pay_1',
      expected_paise: 100000, actual_paise: 0 },
    { uuid: 'f2', type: 'metal_mismatch', severity: 'medium', provider: 'razorpay', provider_payment_id: 'pay_2',
      metal: 'silver', expected_mg: 2000 },
  ],
};

describe('invoice screens routing', () => {
  it('serves each screen and leaves its rendering to the browser', () => {
    for (const path of ['admin/invoice-settings', 'admin/invoices', 'admin/reconciliation']) {
      expect(routes.some((r) => r.path === path)).toBe(true);
      const at = serverRoutes.findIndex((r) => r.path === path);
      expect(at).toBeGreaterThanOrEqual(0);
      expect(at).toBeLessThan(serverRoutes.findIndex((r) => r.path === '**'));
    }
  });

  it('has words for every finding, state and check the server can answer', () => {
    const keys = [
      ...['missing_credit', 'credit_without_captured_payment', 'amount_mismatch', 'metal_mismatch', 'duplicate_credit',
        'refunded_but_credited', 'captured_unrecorded', 'vendor_order_missing', 'vendor_order_failed', 'vendor_order_pending',
        'vendor_order_mismatch', 'vendor_order_reversed_sale'].map((k) => `reconciliation.type.${k}`),
      ...['critical', 'high', 'medium'].map((k) => `reconciliation.severity.${k}`),
      ...['completed', 'skipped', 'failed'].map((k) => `reconciliation.status.${k}`),
      ...['checked', 'no_gateway', 'failed', 'not_available'].map((k) => `reconciliation.check.${k}`),
    ];
    expect(keys.filter((k) => !(k in EN))).toEqual([]);
  });
});

describe('InvoicesApi', () => {
  it('calls the routes of the contract and makes the download link absolute', async () => {
    sessionStorage.clear();
    TestBed.configureTestingModule({
      providers: [provideHttpClient(), provideHttpClientTesting(), { provide: API_BASE_URL, useValue: 'https://shop.example' }],
    });
    session();
    const api = TestBed.inject(InvoicesApi);
    const http = TestBed.inject(HttpTestingController);
    const expectCall = async <T>(call: Promise<T>, method: string, path: string, answer: object, body?: unknown) => {
      const req = http.expectOne(`https://shop.example${path}`);
      expect(req.request.method).toBe(method);
      expect(req.request.headers.get('Authorization')).toBe('Bearer a');
      if (body !== undefined) expect(req.request.body).toEqual(body);
      req.flush(answer);
      return call;
    };
    const settings = { legal_name: 'S', gstin: 'G', state_code: '24', address: 'A', invoice_prefix: 'ABC' };
    await expectCall(api.settings(), 'GET', '/v1/admin/invoice-settings', settings);
    await expectCall(api.saveSettings(settings), 'PUT', '/v1/admin/invoice-settings', settings, settings);
    await expectCall(api.invoices(), 'GET', '/v1/admin/invoices', { items: [] });
    await expectCall(api.invoices('a b'), 'GET', '/v1/admin/invoices?cursor=a+b', { items: [] });
    await expectCall(api.invoice('i1'), 'GET', '/v1/admin/invoices/i1', invoice);
    await expectCall(api.creditNote('i1'), 'POST', '/v1/admin/invoices/i1/credit-note', note);
    const link = await expectCall(api.downloadLink('i1'), 'POST', '/v1/admin/invoices/i1/download-link',
      { url: '/v1/documents/tok', expires_at: '2026-12-01T10:15:00Z' }, {});
    expect(link.url).toBe('https://shop.example/v1/documents/tok');
    await expectCall(api.reports('', ''), 'GET', '/v1/admin/reconciliation/reports', { items: [] });
    await expectCall(api.reports('2026-12-01', '2026-12-05'), 'GET',
      '/v1/admin/reconciliation/reports?from=2026-12-01&to=2026-12-05', { items: [] });
    await expectCall(api.report('r1'), 'GET', '/v1/admin/reconciliation/reports/r1', detail);
    await expectCall(api.versions('2026-12-01'), 'GET', '/v1/admin/reconciliation/days/2026-12-01/versions', { items: [] });
    http.verify();
  });
});

describe('InvoiceSettingsComponent', () => {
  it('starts empty for a shop that never saved, and sends what was typed', async () => {
    const saved = { legal_name: 'My Shop', gstin: '24ABCDE1234F1Z5', state_code: '24', address: 'Road', invoice_prefix: 'ABC' };
    const api = {
      settings: vi.fn().mockRejectedValue(new ApiError(404, 'not_found')),
      saveSettings: vi.fn().mockRejectedValueOnce(new ApiError(400, 'bad_request')).mockResolvedValue(saved),
    };
    const { f, el, seen } = setup(InvoiceSettingsComponent, api);
    await settle(f);
    expect(el.textContent).toContain('⟦invoiceSettings.notSet⟧');
    for (const [k, v] of Object.entries(saved)) type(el, `#inv-${k}`, ` ${v} `);
    submit(el);
    await settle(f);
    expect(api.saveSettings).toHaveBeenCalledWith(saved);
    expect(el.textContent).toContain('⟦invoiceSettings.error.refused⟧');
    submit(el);
    await settle(f);
    expect(el.textContent).toContain('⟦invoiceSettings.saved⟧');
    expect(el.textContent).not.toContain('⟦invoiceSettings.notSet⟧');
    translated(el, seen);
  });

  it('shows no form when the details could not be read', async () => {
    const api = { settings: vi.fn().mockRejectedValue(new ApiError(500, 'internal')) };
    const { f, el } = setup(InvoiceSettingsComponent, api);
    await settle(f);
    expect(el.querySelector('form')).toBeNull();
    expect(el.textContent).toContain('⟦error.generic⟧');
  });
});

describe('InvoicesComponent', () => {
  it('lists, pages on, views one and makes its download link', async () => {
    const api = {
      invoices: vi.fn().mockResolvedValueOnce({ items: [invoice], next_cursor: 'n1' }).mockResolvedValue({ items: [note] }),
      invoice: vi.fn().mockResolvedValue(invoice),
      downloadLink: vi.fn().mockResolvedValue({ url: '/v1/documents/tok', expires_at: '2026-12-01T10:15:00Z' }),
    };
    const { f, el, seen } = setup(InvoicesComponent, api);
    await settle(f);
    expect(el.textContent).toContain('₹9,750.00');
    q(el, '.more').click();
    await settle(f);
    expect(api.invoices).toHaveBeenLastCalledWith('n1');
    expect(el.querySelectorAll('tr[data-invoice]').length).toBe(2);
    expect(el.querySelector('.more')).toBeNull();
    q(el, '.view').click();
    await settle(f);
    expect(api.invoice).toHaveBeenCalledWith('i1');
    expect(q(el, '.detail').textContent).toContain('1.500 g');
    q(el, '.link').click();
    await settle(f);
    expect(q(el, 'a.pdf').getAttribute('href')).toBe('/v1/documents/tok');
    translated(el, seen);
    q(el, '.close').click();
    await settle(f);
    expect(el.querySelector('.detail')).toBeNull();
  });

  it('issues a credit note only after a second click, and says when the sale was not reversed', async () => {
    const api = {
      invoices: vi.fn().mockResolvedValue({ items: [invoice] }),
      invoice: vi.fn().mockResolvedValue(invoice),
      creditNote: vi.fn().mockRejectedValueOnce(new ApiError(409, 'not_reversed')).mockResolvedValue(note),
    };
    const { f, el, seen } = setup(InvoicesComponent, api);
    await settle(f);
    q(el, '.view').click();
    await settle(f);
    q(el, '.credit').click();
    await settle(f);
    expect(api.creditNote).not.toHaveBeenCalled();
    q(el, '.credit-yes').click();
    await settle(f);
    expect(el.textContent).toContain('⟦invoices.error.notReversed⟧');
    q(el, '.credit-yes').click();
    await settle(f);
    expect(api.creditNote).toHaveBeenLastCalledWith('i1');
    expect(q(el, '.detail h2').textContent).toBe(note.number);
    expect(el.querySelector('.credit')).toBeNull();
    expect(api.invoices).toHaveBeenCalledTimes(2);
    translated(el, seen);
  });

  it('goes to the staff sign in when the session has ended', async () => {
    const api = { invoices: vi.fn().mockRejectedValue(new ApiError(401, 'unauthorized')) };
    const { f, nav } = setup(InvoicesComponent, api);
    await settle(f);
    expect(nav).toHaveBeenCalledWith(['/admin/login'], { queryParams: { return: '/admin/invoices' } });
  });
});

describe('ReconciliationComponent', () => {
  it('lists reports for the chosen days, shows one and the versions of its day', async () => {
    const old: Report = { ...report, uuid: 'r0', version: 1, is_current: false, status: 'failed' };
    const api = {
      reports: vi.fn().mockResolvedValue([report]),
      report: vi.fn().mockResolvedValue(detail),
      versions: vi.fn().mockResolvedValue([report, old]),
    };
    const { f, el, seen } = setup(ReconciliationComponent, api);
    await settle(f);
    expect(api.reports).toHaveBeenCalledWith('', '');
    type(el, '#rec-from', '2026-12-01');
    type(el, '#rec-to', '2026-12-05');
    submit(el);
    await settle(f);
    expect(api.reports).toHaveBeenLastCalledWith('2026-12-01', '2026-12-05');

    q(el, '.reports .view').click();
    await settle(f);
    expect(api.report).toHaveBeenCalledWith('r1');
    const rows = el.querySelectorAll('.findings tbody tr');
    expect(rows[0]!.textContent).toContain('₹1,000.00');
    expect(rows[0]!.textContent).toContain('₹0.00');
    expect(rows[1]!.textContent).toContain('2.000 g');
    expect(rows[1]!.textContent).toContain('–');

    q(el, '.history').click();
    await settle(f);
    expect(api.versions).toHaveBeenCalledWith('2026-12-01');
    expect(el.querySelectorAll('.versions li').length).toBe(2);
    translated(el, seen);
  });
});
