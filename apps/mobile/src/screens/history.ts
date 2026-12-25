import { ApiError } from '../api';
import { button, element } from '../dom';
import { grams, rupees, when } from '../format';
import { t } from '../i18n';
import { Context, fail, fill, list, notice, screen, View } from './context';

interface Entry {
  kind: string;
  metal: string;
  quantity_mg: number;
  amount_paise: number;
  created_at: string;
  /** Present on purchases only: what an invoice is asked for. */
  transaction_uuid?: string;
}

interface Invoice {
  number: string;
  total_paise: number;
  tax: { taxable_paise: number; cgst_paise: number; sgst_paise: number; igst_paise: number };
}

const REFUSALS: Record<string, string> = {
  not_invoiceable: 'error.notInvoiceable',
  profile_incomplete: 'error.profileIncomplete',
  invoice_not_configured: 'error.invoiceNotConfigured',
};

/** The button of a purchase. The server makes the invoice the first time and returns the same one after that. */
function invoice(context: Context, transaction: string): Node[] {
  const { doc, api } = context;
  const answer = element(doc, 'div');
  const ask = button(doc, t('history.invoice'), async () => {
    if (ask.disabled) return;
    ask.disabled = true;
    answer.textContent = '';
    try {
      const made = (await api.authed('/v1/invoices', { method: 'POST', body: { transaction_uuid: transaction } })) as Invoice;
      if (typeof made?.number !== 'string' || !made.tax) throw new ApiError(0, 'bad_answer');
      const amounts: [string, number][] = [
        ['invoice.total', made.total_paise],
        ['invoice.taxable', made.tax.taxable_paise],
        ['invoice.cgst', made.tax.cgst_paise],
        ['invoice.sgst', made.tax.sgst_paise],
        ['invoice.igst', made.tax.igst_paise],
      ];
      answer.replaceChildren(
        element(doc, 'p', `${t('invoice.number')} ${made.number}`),
        ...amounts.map(([key, paise]) => element(doc, 'p', `${t(key)}: ${rupees(paise)}`)),
      );
      ask.remove();
    } catch (error) {
      const refusal = error instanceof ApiError ? REFUSALS[error.code] : undefined;
      if (refusal) answer.textContent = t(refusal);
      else fail(context, answer, error);
      ask.disabled = false;
    }
  });
  answer.setAttribute('role', 'status');
  return [ask, answer];
}

async function page(context: Context, before: string): Promise<{ rows: HTMLElement[]; next: string }> {
  const { doc, api } = context;
  const answer = await api.authed(`/v1/wallet/passbook${before ? `?before=${encodeURIComponent(before)}` : ''}`);
  const rows = list<Entry>(answer, 'entries').map((e) =>
    element(doc, 'li', undefined, [
      element(doc, 'strong', t(`kind.${e.kind}`)),
      element(doc, 'span', ` ${t(`metal.${e.metal}`)} ${grams(e.quantity_mg)} · ${e.amount_paise ? `${rupees(e.amount_paise)} · ` : ''}${when(e.created_at)}`),
      ...(e.transaction_uuid ? invoice(context, e.transaction_uuid) : []),
    ]),
  );
  const next = (answer as { next_before?: unknown }).next_before;
  return { rows, next: typeof next === 'string' ? next : '' };
}

export const history: View = (context) => {
  const { doc } = context;
  const body = element(doc, 'div');
  void fill(context, body, async () => {
    const first = await page(context, '');
    if (first.rows.length === 0) return [element(doc, 'p', t('history.empty'))];
    const rows = element(doc, 'ul', undefined, first.rows);
    const line = notice(doc);
    let next = first.next;
    let busy = false;
    const more = button(doc, t('history.more'), async () => {
      // A second tap must not add the same page twice.
      if (busy) return;
      busy = true;
      more.disabled = true;
      line.textContent = '';
      try {
        const older = await page(context, next);
        rows.append(...older.rows);
        next = older.next;
        if (!next) more.remove();
      } catch (error) {
        fail(context, line, error);
      } finally {
        busy = false;
        more.disabled = false;
      }
    });
    return next ? [rows, more, line] : [rows];
  });
  return screen(doc, 'history.title', [body]);
};
