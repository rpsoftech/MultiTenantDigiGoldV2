import { button, choice, element, field, form } from '../dom';
import { grams, parseRupees, rupees } from '../format';
import { t } from '../i18n';
import { SignedOutError } from '../api';
import { Attempt } from '../purchase';
import { Context, message, notice, screen, View } from './context';
import { lastPayment } from './last-payment';
import { liveRates } from './rates';
import { signIn } from './sign-in';

/** Today's prices, buying online, and how to buy at the counter. */
export const buy: View = (context) => {
  const { doc } = context;
  const rates = liveRates(context);
  return screen(doc, 'buy.title', [
    element(doc, 'h3', t('buy.rates')),
    rates.node,
    element(doc, 'h3', t('buy.online')),
    online(context, () => void rates.refresh()),
    element(doc, 'h3', t('buy.counter')),
    element(doc, 'p', t('buy.steps')),
    element(doc, 'p', t('buy.note')),
  ]);
};

function online(context: Context, loadRates: () => void): HTMLElement {
  const { doc, api, purchase } = context;
  const root = element(doc, 'div');
  const line = notice(doc);
  const toKyc = button(doc, t('buy.kyc'), () => {
    // A new price is asked for after the check, so this one and its refusal go.
    purchase.reset();
    context.go('kyc');
  });
  // Made once the customer is known to be signed in. It gives way to the purchase being made.
  let earlier: HTMLElement | null = null;

  /** Runs one step of the purchase. Its failure is on the flow, for `draw` to show. */
  const step = async (work: Promise<void>) => {
    try {
      await work;
    } catch (error) {
      if (error instanceof SignedOutError) return context.signedOut();
      console.error(error instanceof Error ? error.message : error);
      const code = (error as { code?: unknown }).code;
      if (code === 'price_moved' || code === 'market_closed') loadRates();
    }
  };

  const ask = () => {
    const metal = choice(doc, 'metal', 'buy.metal', [
      ['gold', 'metal.gold'],
      ['silver', 'metal.silver'],
    ]);
    const amount = field(doc, 'amount', 'buy.amount', { inputmode: 'decimal', autocomplete: 'off' });
    const entry = form(doc, [metal.label, amount.label], t('buy.getPrice'), async () => {
      line.textContent = '';
      const paise = parseRupees(amount.input.value);
      if (paise === null) {
        line.textContent = t('error.amount');
        return;
      }
      await step(purchase.quote(metal.select.value, paise));
    });
    return entry;
  };
  // Built once, so that a redraw does not lose what is being typed.
  let entry: HTMLElement | null = null;

  const draw = () => {
    // The call may have been started by a screen since replaced, so the one showing asks for the sign in.
    if (purchase.error instanceof SignedOutError) {
      purchase.error = null;
      return context.signedOut();
    }
    const a = purchase.attempt;
    line.textContent = purchase.error ? message(purchase.error) : '';
    toKyc.hidden = (purchase.error as { code?: unknown } | null)?.code !== 'kyc_required';
    if (!a) {
      entry ??= ask();
      if (entry.parentElement !== root) root.replaceChildren(earlier!, entry, line, toKyc);
      earlier!.hidden = false;
      return;
    }
    entry = null;
    earlier!.hidden = true;
    root.replaceChildren(earlier!, ...attempt(a), line, toKyc);
  };

  const attempt = (a: Attempt): Node[] => {
    const q = a.quote;
    const p = a.purchase;
    const rows: [string, string][] = p
      ? [
          ['buy.rate', rupees(p.rate_paise_g)],
          ['buy.quantity', grams(p.quantity_mg)],
          ['buy.total', rupees(p.amount_paise)],
        ]
      : [
          ['buy.rate', rupees(q.final_rate_paise_g)],
          ['buy.gst', rupees(q.gst_paise_g)],
          ['buy.quantity', grams(q.quantity_mg)],
          ['buy.total', rupees(q.amount_paise)],
        ];
    const nodes: Node[] = rows.map(([key, value]) => element(doc, 'p', `${t(key)}: ${value}`));
    const say = (key: string) => nodes.push(element(doc, 'p', t(key)));
    const offer = (key: string, run: () => unknown, off = false) => {
      const node = button(doc, t(key), run);
      node.disabled = off || purchase.busy;
      nodes.push(node);
    };

    const settled = purchase.settled;
    if (settled) {
      say(settled === 'paid' ? 'buy.paid' : `buy.state.${settled}`);
      if (a.balanceMg !== null) nodes.push(element(doc, 'p', `${t('buy.done')} ${grams(a.balanceMg)}`));
      offer('buy.again', () => purchase.reset());
      return nodes;
    }
    if (a.unchanged && !purchase.busy) say('buy.notYet');
    if (a.proof) {
      if (!a.rejected) say('buy.processing');
      say('buy.unconfirmed');
      offer('buy.checkStatus', () => step(purchase.check()));
      offer('buy.startOver', () => purchase.reset());
      return nodes;
    }
    const expired = purchase.left <= 0;
    if (expired) say('error.priceExpired');
    else nodes.push(countdown(a));
    if (a.opened) {
      // The app was not told of a payment, but one may have been made in another app.
      if (a.notPaid && !expired) say('buy.notPaid');
      say('buy.unconfirmed');
      offer('buy.checkStatus', () => step(purchase.check()));
    }
    offer('buy.confirm', () => step(purchase.pay()), expired || a.blocked);
    offer(expired || a.blocked ? 'buy.newPrice' : 'buy.cancel', () => purchase.reset());
    return nodes;
  };

  /** Time left of the lock. It stops itself when it leaves the page, and redraws once when the lock runs out. */
  const countdown = (a: Attempt): HTMLElement => {
    const node = element(doc, 'p');
    node.setAttribute('role', 'timer');
    const show = () => {
      const seconds = Math.ceil(purchase.left / 1000);
      node.textContent = `${t('buy.lockEnds')} ${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`;
    };
    show();
    const timer = setInterval(() => {
      if (!node.isConnected || purchase.attempt !== a) return clearInterval(timer);
      if (purchase.left > 0) return show();
      clearInterval(timer);
      draw();
    }, 500);
    return node;
  };

  const start = async () => {
    if (!(await api.signedIn())) {
      root.replaceChildren(
        button(doc, t('buy.signIn'), () => root.replaceChildren(signIn(context, context.signedOut))),
      );
      return;
    }
    purchase.ownedBy(await api.customer());
    earlier = lastPayment(context);
    purchase.watch(draw);
    draw();
  };
  void start();
  return root;
}
