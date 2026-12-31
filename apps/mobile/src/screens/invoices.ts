import { ApiError } from '../api';
import { button, element, field, form } from '../dom';
import { grams, rupees, when } from '../format';
import { t } from '../i18n';
import { Context, fail, fill, list, notice, paged, screen, View } from './context';
import { pdfLink } from './pdf';

interface Invoice {
  uuid: string;
  kind: string;
  number: string;
  issued_at: string;
  seller: Record<string, string>;
  buyer: Record<string, string>;
  metal: string;
  quantity_mg: number;
  rate_paise_g: number;
  total_paise: number;
  tax: { taxable_paise: number; cgst_paise: number; sgst_paise: number; igst_paise: number };
}

interface Totals {
  opening_mg: number;
  closing_mg: number;
}

interface Statement {
  uuid: string;
  month: string;
  gold: Totals;
  silver: Totals;
  lines?: { occurred_at: string; type: string; metal: string; quantity_mg: number; amount_paise: number }[];
}

/** The customer's GST invoices and monthly statements. Every number shown is the server's. */
export const invoices: View = (context) => {
  const { doc } = context;
  const body = element(doc, 'div');

  const showList = () => {
    context.deeper(null);
    const made = element(doc, 'div');
    const months = element(doc, 'div');
    body.replaceChildren(made, element(doc, 'h3', t('statements.title')), issue(context, () => loadMonths()), months);
    const loadMonths = () => void fill(context, months, () => statements(context, showStatement));
    void fill(context, made, () => paged(context, (cursor) => page(context, cursor, showInvoice), 'invoices.empty'));
    loadMonths();
  };
  const open = (load: () => Promise<Node[]>) => {
    context.deeper(showList);
    const detail = element(doc, 'div');
    body.replaceChildren(button(doc, t('common.back'), showList), detail);
    void fill(context, detail, load);
  };
  const showInvoice = (uuid: string) => open(() => invoice(context, uuid));
  const showStatement = (uuid: string) => open(() => statement(context, uuid));

  showList();
  return screen(doc, 'invoices.title', [body]);
};

async function page(context: Context, cursor: string, show: (uuid: string) => void): Promise<{ rows: HTMLElement[]; next: string }> {
  const { doc, api } = context;
  const answer = await api.authed(`/v1/invoices${cursor ? `?cursor=${encodeURIComponent(cursor)}` : ''}`);
  const rows = list<Invoice>(answer, 'items').map((i) =>
    element(doc, 'li', undefined, [
      element(doc, 'strong', i.number),
      element(
        doc,
        'p',
        `${t(`invoice.kind.${i.kind}`)} · ${when(i.issued_at)} · ${rupees(i.total_paise)} · ${t(`metal.${i.metal}`)} ${grams(i.quantity_mg)}`,
      ),
      button(doc, t('common.open'), () => show(i.uuid)),
    ]),
  );
  const next = (answer as { next_cursor?: unknown }).next_cursor;
  return { rows, next: typeof next === 'string' ? next : '' };
}

async function invoice(context: Context, uuid: string): Promise<Node[]> {
  const { doc, api } = context;
  const i = (await api.authed(`/v1/invoices/${encodeURIComponent(uuid)}`)) as Invoice;
  if (typeof i?.number !== 'string' || !i.tax || !i.seller || !i.buyer) throw new ApiError(0, 'bad_answer');
  const rows: [string, string][] = [
    ['invoices.seller', `${i.seller['name'] ?? ''} ${i.seller['gstin'] ?? ''}`.trim()],
    ['invoices.buyer', i.buyer['name'] ?? ''],
    ['buy.rate', rupees(i.rate_paise_g)],
    ['invoice.taxable', rupees(i.tax.taxable_paise)],
    ['invoice.cgst', rupees(i.tax.cgst_paise)],
    ['invoice.sgst', rupees(i.tax.sgst_paise)],
    ['invoice.igst', rupees(i.tax.igst_paise)],
    ['invoice.total', rupees(i.total_paise)],
  ];
  return [
    element(doc, 'h3', `${t(`invoice.kind.${i.kind}`)} ${i.number}`),
    element(doc, 'p', `${when(i.issued_at)} · ${t(`metal.${i.metal}`)} ${grams(i.quantity_mg)}`),
    ...rows.map(([key, value]) => element(doc, 'p', `${t(key)}: ${value}`)),
    pdfLink(context, 'invoices', i.uuid),
  ];
}

/** Asks for the statement of a month that has ended. The server returns the same one every time after the first. */
function issue(context: Context, done: () => void): HTMLElement {
  const { doc, api } = context;
  const month = field(doc, 'month', 'statements.month', { type: 'month' });
  const line = notice(doc);
  const entry = form(doc, [month.label], t('statements.issue'), async () => {
    line.textContent = '';
    const value = month.input.value.trim();
    if (!/^\d{4}-\d{2}$/.test(value)) {
      line.textContent = t('error.month');
      return;
    }
    try {
      await api.authed('/v1/statements', { method: 'POST', body: { month: value } });
      done();
    } catch (error) {
      if (error instanceof ApiError && error.code === 'month_not_ended') line.textContent = t('error.monthNotEnded');
      else if (error instanceof ApiError && error.code === 'bad_request') line.textContent = t('error.month');
      else fail(context, line, error);
    }
  });
  return element(doc, 'div', undefined, [entry, line]);
}

function totals(doc: Document, s: Statement): HTMLElement[] {
  return (['gold', 'silver'] as const).map((metal) =>
    element(doc, 'p', `${t(`metal.${metal}`)}: ${grams(s[metal].opening_mg)} → ${grams(s[metal].closing_mg)}`),
  );
}

async function statements(context: Context, show: (uuid: string) => void): Promise<Node[]> {
  const { doc, api } = context;
  const items = list<Statement>(await api.authed('/v1/statements'), 'items');
  if (items.length === 0) return [element(doc, 'p', t('statements.empty'))];
  const rows = items.map((s) =>
    element(doc, 'li', undefined, [
      element(doc, 'strong', s.month),
      ...totals(doc, s),
      button(doc, t('common.open'), () => show(s.uuid)),
    ]),
  );
  return [element(doc, 'ul', undefined, rows)];
}

async function statement(context: Context, uuid: string): Promise<Node[]> {
  const { doc, api } = context;
  const s = (await api.authed(`/v1/statements/${encodeURIComponent(uuid)}`)) as Statement;
  if (typeof s?.month !== 'string' || !s.gold || !s.silver) throw new ApiError(0, 'bad_answer');
  const lines = (s.lines ?? []).map((l) =>
    element(
      doc,
      'li',
      `${when(l.occurred_at)} · ${t(`kind.${l.type}`)} · ${t(`metal.${l.metal}`)} ${grams(l.quantity_mg)}${
        l.amount_paise ? ` · ${rupees(l.amount_paise)}` : ''
      }`,
    ),
  );
  return [
    element(doc, 'h3', s.month),
    ...totals(doc, s),
    element(doc, 'ul', undefined, lines),
    pdfLink(context, 'statements', s.uuid),
  ];
}
