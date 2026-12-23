import { button, choice, element, field, form } from '../dom';
import { parseRupees, rupees, when } from '../format';
import { t } from '../i18n';
import { Context, fail, fill, list, notice, screen, unsettled, View } from './context';

interface Plan {
  uuid: string;
  metal: string;
  amount_paise: number;
  frequency: string;
  status: string;
  next_run_at?: string;
}

async function plans(context: Context, line: HTMLElement, reload: () => void): Promise<Node[]> {
  const { doc, api } = context;
  const items = list<Plan>(await api.authed('/v1/sips'), 'sips');
  if (items.length === 0) return [element(doc, 'p', t('sip.empty'))];
  return items.map((plan) => {
    const act = (action: 'pause' | 'resume' | 'cancel', label: string) => {
      const node = button(doc, t(label), async () => {
        if (action === 'cancel' && !doc.defaultView?.confirm(t('sip.confirmCancel'))) return;
        // One change to a plan at a time: its other buttons wait too.
        const card = [...(node.parentElement?.querySelectorAll('button') ?? [])];
        for (const other of card) other.disabled = true;
        line.textContent = '';
        try {
          // The server answers the same when the plan is already in that state, so a retry is safe.
          await api.authed(`/v1/sips/${encodeURIComponent(plan.uuid)}/${action}`, { method: 'POST' });
          reload();
        } catch (error) {
          for (const other of card) other.disabled = false;
          fail(context, line, error);
        }
      });
      return node;
    };
    const next = plan.next_run_at ? ` · ${t('sip.next')}: ${when(plan.next_run_at)}` : '';
    const about = `${t(`metal.${plan.metal}`)} ${rupees(plan.amount_paise)} · ${t(`frequency.${plan.frequency}`)} · ${t(`status.${plan.status}`)}${next}`;
    const actions: Node[] = [];
    if (plan.status === 'active') actions.push(act('pause', 'sip.pause'));
    if (plan.status === 'paused') actions.push(act('resume', 'sip.resume'));
    if (plan.status !== 'cancelled') actions.push(act('cancel', 'sip.cancel'));
    return element(doc, 'article', undefined, [element(doc, 'p', about), ...actions]);
  });
}

export const sip: View = (context) => {
  const { doc, api, intents } = context;
  const body = element(doc, 'div');
  const line = notice(doc);
  const reload = () => void fill(context, body, () => plans(context, line, reload));

  const metal = choice(doc, 'metal', 'sip.metal', [
    ['gold', 'metal.gold'],
    ['silver', 'metal.silver'],
  ]);
  const amount = field(doc, 'amount', 'sip.amount', { inputmode: 'decimal' });
  const frequency = choice(doc, 'frequency', 'sip.frequency', [
    ['daily', 'frequency.daily'],
    ['weekly', 'frequency.weekly'],
    ['monthly', 'frequency.monthly'],
  ]);
  const weekday = choice(doc, 'day_of_week', 'sip.weekday', ['1', '2', '3', '4', '5'].map((d) => [d, `weekday.${d}`]));
  const monthDay = field(doc, 'day_of_month', 'sip.monthDay', { inputmode: 'numeric', maxlength: '2' });
  const days = () => {
    weekday.label.hidden = frequency.select.value !== 'weekly';
    monthDay.label.hidden = frequency.select.value !== 'monthly';
  };
  frequency.select.addEventListener('change', days);
  days();

  const start = form(doc, [metal.label, amount.label, frequency.label, weekday.label, monthDay.label], t('sip.start'), async () => {
    line.textContent = '';
    const amountPaise = parseRupees(amount.input.value);
    if (amountPaise === null) {
      line.textContent = t('error.amount');
      return;
    }
    const plan: Record<string, unknown> = { metal: metal.select.value, amount_paise: amountPaise, frequency: frequency.select.value };
    if (plan['frequency'] === 'weekly') plan['day_of_week'] = Number(weekday.select.value);
    if (plan['frequency'] === 'monthly') {
      const day = Number(monthDay.input.value);
      if (!Number.isInteger(day) || day < 1 || day > 28) {
        line.textContent = t('error.day');
        return;
      }
      plan['day_of_month'] = day;
    }
    try {
      await api.authed('/v1/sips', { method: 'POST', body: plan, key: intents.sip.keyFor(plan) });
      intents.sip.done();
      amount.input.value = '';
      line.textContent = t('sip.started');
      reload();
    } catch (error) {
      if (!unsettled(error)) intents.sip.done();
      fail(context, line, error);
    }
  });

  reload();
  return screen(doc, 'sip.title', [
    body,
    element(doc, 'h3', t('sip.new')),
    element(doc, 'p', t('sip.weekdaysOnly')),
    start,
    line,
  ]);
};
