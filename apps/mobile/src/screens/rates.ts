import { Api } from '../api';
import { element } from '../dom';
import { rupees } from '../format';
import { t } from '../i18n';
import { keepFresh } from '../refresh';
import { Context, list, message, notice } from './context';

interface Rate {
  metal: string;
  available: boolean;
  reason?: string;
  final_rate_paise_g?: number;
}

const REASONS: Record<string, string> = {
  market_closed: 'rates.marketClosed',
  stale_rate: 'rates.paused',
  rates_unavailable: 'rates.paused',
};

/** The request under way, so that a screen opened again never adds a second one. */
const asking = new WeakMap<Api, Promise<unknown>>();

function ask(api: Api): Promise<unknown> {
  let answer = asking.get(api);
  if (!answer) {
    answer = api.open('/v1/rates').finally(() => asking.delete(api));
    asking.set(api, answer);
  }
  return answer;
}

/** Today's prices, kept up to date while they are on screen. After a failure the last ones are marked as old. */
export function liveRates(context: Context): { node: HTMLElement; refresh: () => Promise<void> } {
  const { doc, api } = context;
  const rows = element(doc, 'div', undefined, [element(doc, 'p', t('common.loading'))]);
  const line = notice(doc);
  const node = element(doc, 'div', undefined, [rows, line]);
  let shown = false;

  const load = async () => {
    try {
      const rates = list<Rate>(await ask(api), 'rates');
      rows.replaceChildren(
        ...rates.map((r) => {
          const price =
            r.available && typeof r.final_rate_paise_g === 'number'
              ? rupees(r.final_rate_paise_g)
              : t(REASONS[r.reason ?? ''] ?? 'buy.unavailable');
          return element(doc, 'p', `${t(`metal.${r.metal}`)}: ${price}`);
        }),
      );
      shown = true;
      rows.className = '';
      line.textContent = '';
    } catch (error) {
      console.error(error instanceof Error ? error.message : error);
      if (shown) {
        rows.className = 'old';
        line.textContent = t('rates.old');
      } else {
        rows.replaceChildren();
        line.textContent = message(error);
      }
    }
  };

  return { node, refresh: keepFresh(doc, node, load) };
}
