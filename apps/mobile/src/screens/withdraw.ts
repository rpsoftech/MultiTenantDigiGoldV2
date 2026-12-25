import { choice, element, field, form } from '../dom';
import { grams, parseGrams, when } from '../format';
import { t } from '../i18n';
import { Context, fail, fill, list, notice, screen, unsettled, View } from './context';

interface Request {
  status: string;
  metal: string;
  quantity_mg: number;
  payout_type: string;
  created_at: string;
  expires_at: string;
  otp?: string;
  /** A fraud check holds the request: there is no usable code until the shop releases it. */
  on_hold?: boolean;
}

async function requests(context: Context): Promise<Node[]> {
  const { doc, api } = context;
  const items = list<Request>(await api.authed('/v1/withdrawals'), 'withdrawals');
  if (items.length === 0) return [element(doc, 'p', t('withdraw.empty'))];
  return items.map((r) =>
    element(
      doc,
      'p',
      `${t(`metal.${r.metal}`)} ${grams(r.quantity_mg)} · ${t(`payout.${r.payout_type}`)} · ${
        r.on_hold ? t('withdraw.underReviewTitle') : t(`status.${r.status}`)
      } · ${when(r.created_at)}`,
    ),
  );
}

/** Asks to take metal out. The wallet is only debited at the counter, when the staff enter the customer's code. */
export const withdraw: View = (context) => {
  const { doc, api, intents } = context;
  const body = element(doc, 'div');
  const line = notice(doc);
  // The code is shown once, here. It is never stored on the device.
  const code = element(doc, 'div');
  const reload = () => void fill(context, body, () => requests(context));

  const metal = choice(doc, 'metal', 'withdraw.metal', [
    ['gold', 'metal.gold'],
    ['silver', 'metal.silver'],
  ]);
  const quantity = field(doc, 'grams', 'withdraw.grams', { inputmode: 'decimal' });
  const payout = choice(doc, 'payout_type', 'withdraw.payout', [
    ['cash', 'payout.cash'],
    ['coin', 'payout.coin'],
    ['ornament_rebate', 'payout.ornament_rebate'],
  ]);
  const ask = form(doc, [metal.label, quantity.label, payout.label], t('withdraw.ask'), async () => {
    line.textContent = '';
    code.replaceChildren();
    const quantityMg = parseGrams(quantity.input.value);
    if (quantityMg === null) {
      line.textContent = t('error.grams');
      return;
    }
    const request = { metal: metal.select.value, quantity_mg: quantityMg, payout_type: payout.select.value };
    try {
      const made = (await api.authed('/v1/withdrawals', {
        method: 'POST',
        body: request,
        key: intents.withdraw.keyFor(request),
      })) as Request;
      intents.withdraw.done();
      quantity.input.value = '';
      if (made.on_hold) {
        // Its expiry is the review limit, not the life of a code, so neither is shown.
        code.replaceChildren(element(doc, 'h3', t('withdraw.underReviewTitle')), element(doc, 'p', t('withdraw.underReview')));
      } else if (made.otp) {
        const until = when(made.expires_at);
        code.replaceChildren(
          element(doc, 'h3', t('withdraw.code')),
          element(doc, 'output', made.otp),
          element(doc, 'p', t('withdraw.show')),
          ...(until ? [element(doc, 'p', `${t('withdraw.until')} ${until}`)] : []),
        );
      } else {
        line.textContent = t('withdraw.sent');
      }
      reload();
    } catch (error) {
      if (!unsettled(error)) intents.withdraw.done();
      fail(context, line, error);
    }
  });

  reload();
  return screen(doc, 'withdraw.title', [
    ask,
    line,
    code,
    element(doc, 'h3', t('withdraw.requests')),
    body,
  ]);
};
