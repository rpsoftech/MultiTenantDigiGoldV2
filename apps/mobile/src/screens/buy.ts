import { element } from '../dom';
import { rupees } from '../format';
import { t } from '../i18n';
import { fill, list, screen, View } from './context';

interface Rate {
  metal: string;
  available: boolean;
  final_rate_paise_g?: number;
}

/** How to buy at the counter, with the day's prices. Nothing is bought from here. */
export const buy: View = (context) => {
  const { doc, api } = context;
  const body = element(doc, 'div');
  void fill(context, body, async () =>
    list<Rate>(await api.open('/v1/rates'), 'rates').map((r) => {
      const price = r.available && typeof r.final_rate_paise_g === 'number' ? rupees(r.final_rate_paise_g) : t('buy.unavailable');
      return element(doc, 'p', `${t(`metal.${r.metal}`)}: ${price}`);
    }),
  );
  return screen(doc, 'buy.title', [
    element(doc, 'p', t('buy.steps')),
    element(doc, 'h3', t('buy.rates')),
    body,
    element(doc, 'p', t('buy.note')),
  ]);
};
