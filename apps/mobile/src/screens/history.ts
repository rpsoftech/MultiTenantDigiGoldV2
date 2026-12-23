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
}

async function page(context: Context, before: string): Promise<{ rows: HTMLElement[]; next: string }> {
  const { doc, api } = context;
  const answer = await api.authed(`/v1/wallet/passbook${before ? `?before=${encodeURIComponent(before)}` : ''}`);
  const rows = list<Entry>(answer, 'entries').map((e) =>
    element(doc, 'li', undefined, [
      element(doc, 'strong', t(`kind.${e.kind}`)),
      element(doc, 'span', ` ${t(`metal.${e.metal}`)} ${grams(e.quantity_mg)} · ${rupees(e.amount_paise)} · ${when(e.created_at)}`),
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
