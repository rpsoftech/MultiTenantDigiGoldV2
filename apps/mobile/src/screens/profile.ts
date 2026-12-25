import { ApiError } from '../api';
import { element, field, form } from '../dom';
import { t } from '../i18n';
import { fail, fill, notice, screen, View } from './context';

const FIELDS = [
  { name: 'first_name', type: 'text', max: '100', autocomplete: 'given-name' },
  { name: 'last_name', type: 'text', max: '100', autocomplete: 'family-name' },
  { name: 'address', type: 'text', max: '500', autocomplete: 'street-address' },
  { name: 'email', type: 'email', max: '254', autocomplete: 'email' },
] as const;

/** The customer's name, address and email. Invoices issued from then on name the buyer with them. */
export const profile: View = (context) => {
  const { doc, api } = context;
  const body = element(doc, 'div');
  void fill(context, body, async () => {
    const stored = (await api.authed('/v1/profile')) as Record<string, unknown> | null;
    // No form without an answer: an empty one would overwrite what is stored.
    if (FIELDS.some((f) => typeof stored?.[f.name] !== 'string')) throw new ApiError(0, 'bad_answer');
    const inputs = FIELDS.map((f) => {
      const made = field(doc, f.name, `profile.${f.name}`, { type: f.type, maxlength: f.max, autocomplete: f.autocomplete });
      made.input.value = stored![f.name] as string;
      return made;
    });
    const line = notice(doc);
    const entry = form(doc, inputs.map((i) => i.label), t('profile.save'), async () => {
      line.textContent = '';
      const values = Object.fromEntries(inputs.map((i) => [i.input.name, i.input.value.trim()]));
      if (!values['first_name']) {
        line.textContent = t('error.nameNeeded');
        return;
      }
      try {
        await api.authed('/v1/profile', { method: 'PUT', body: values });
        line.textContent = t('profile.saved');
      } catch (error) {
        if (error instanceof ApiError && error.code === 'bad_request') line.textContent = t('error.invalidProfile');
        else if (error instanceof ApiError && error.code === 'name_locked') await restoreName(line, inputs);
        else fail(context, line, error);
      }
    });
    return [element(doc, 'p', t('profile.why')), entry, line];
  });
  /** Puts the verified names back, so that the next save carries the other changes. */
  async function restoreName(line: HTMLElement, inputs: { input: HTMLInputElement }[]): Promise<void> {
    try {
      const stored = (await api.authed('/v1/profile')) as Record<string, unknown> | null;
      for (const { input } of inputs) {
        if (input.name !== 'first_name' && input.name !== 'last_name') continue;
        const name = stored?.[input.name];
        if (typeof name !== 'string') throw new ApiError(0, 'bad_answer');
        input.value = name;
      }
      line.textContent = t('error.nameLocked');
    } catch (error) {
      fail(context, line, error);
    }
  }

  return screen(doc, 'profile.title', [body]);
};
