import { ApiError } from '../api';
import { element } from '../dom';
import { grams } from '../format';
import { t } from '../i18n';
import { fill, screen, View } from './context';

export const balance: View = (context) => {
  const { doc, api } = context;
  const body = element(doc, 'div');
  void fill(context, body, async () => {
    const held = (await api.authed('/v1/wallet/balance')) as { gold_mg?: unknown; silver_mg?: unknown } | null;
    if (typeof held?.gold_mg !== 'number' || typeof held.silver_mg !== 'number') throw new ApiError(0, 'bad_answer');
    return [
      element(doc, 'p', `${t('balance.gold')}: ${grams(held.gold_mg)}`),
      element(doc, 'p', `${t('balance.silver')}: ${grams(held.silver_mg)}`),
    ];
  });
  return screen(doc, 'balance.title', [body]);
};
