import { button, element } from '../dom';
import { grams, rupees, when } from '../format';
import { t } from '../i18n';
import { SignedOutError } from '../api';
import { Purchase } from '../purchase';
import { Context, fail, list, notice } from './context';

/** Payments still in progress, however old they are. */
const IN_PROGRESS = ['awaiting_payment', 'refund_pending'];
/** A payment this new is shown in whatever state it ended: the app may have been closed in the middle of it. */
const RECENT_MS = 30 * 60_000;

/**
 * The payment the customer may be looking for after the app was closed. Its state is the server's; the app keeps
 * nothing about it. It can only be looked up again, never paid from here, so money cannot leave twice.
 */
export function lastPayment(context: Context): HTMLElement {
  const { doc, api } = context;
  const root = element(doc, 'div');

  const draw = (p: Purchase) => {
    const line = notice(doc);
    const nodes: Node[] = [
      element(doc, 'h3', t('lastPayment.title')),
      element(doc, 'p', t(`payments.state.${p.state}`)),
      element(doc, 'p', `${t(`metal.${p.metal}`)} ${grams(p.quantity_mg)} · ${rupees(p.amount_paise)} · ${when(p.created_at)}`),
    ];
    if (p.state === 'awaiting_payment' || p.state === 'expired') nodes.push(element(doc, 'p', t('buy.unconfirmed')));
    if (IN_PROGRESS.includes(p.state)) {
      const again = button(doc, t('buy.checkStatus'), async () => {
        if (again.disabled) return;
        again.disabled = true;
        line.textContent = '';
        try {
          draw((await api.authed(`/v1/purchases/${encodeURIComponent(p.uuid)}`)) as Purchase);
        } catch (error) {
          fail(context, line, error);
          again.disabled = false;
        }
      });
      nodes.push(again);
    }
    root.className = 'card';
    root.replaceChildren(...nodes, line);
  };

  void (async () => {
    if (!(await api.signedIn())) return;
    try {
      const items = list<Purchase>(await api.authed('/v1/purchases'), 'items');
      const newest = items[0];
      const found =
        newest && Date.now() - Date.parse(newest.created_at) < RECENT_MS ? newest : items.find((p) => IN_PROGRESS.includes(p.state));
      if (found) draw(found);
    } catch (error) {
      // An extra on this screen: the payments screen says what went wrong.
      if (error instanceof SignedOutError) context.signedOut();
      else console.error(error instanceof Error ? error.message : error);
    }
  })();
  return root;
}
