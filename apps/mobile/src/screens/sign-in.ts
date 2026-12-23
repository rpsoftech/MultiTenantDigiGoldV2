import { ApiError } from '../api';
import { button, element, field, form } from '../dom';
import { t } from '../i18n';
import { Context, message, notice } from './context';

/** Sign in with the mobile number and the one time code sent to it. */
export function signIn(context: Context, done: () => void): HTMLElement {
  const { doc, api } = context;
  const root = element(doc, 'section');
  root.className = 'screen';
  const line = notice(doc);
  // A wrong code is a 401 from the sign in routes. It is not a session that ended.
  const explain = (error: unknown) =>
    (line.textContent = error instanceof ApiError && error.code === 'invalid_code' ? t('error.code') : message(error));

  const askPhone = () => {
    const phone = field(doc, 'phone', 'signIn.phone', { type: 'tel', autocomplete: 'tel', maxlength: '15' });
    const entry = form(doc, [phone.label], t('signIn.send'), async () => {
      line.textContent = '';
      try {
        await api.requestCode(phone.input.value.trim());
        askCode(phone.input.value.trim());
      } catch (error) {
        explain(error);
      }
    });
    root.replaceChildren(element(doc, 'h2', t('signIn.title')), entry, line);
  };

  const askCode = (number: string) => {
    const code = field(doc, 'otp', 'signIn.code', { inputmode: 'numeric', autocomplete: 'one-time-code', maxlength: '6' });
    const entry = form(doc, [code.label], t('signIn.verify'), async () => {
      line.textContent = '';
      try {
        await api.verifyCode(number, code.input.value.trim());
        done();
      } catch (error) {
        explain(error);
      }
    });
    root.replaceChildren(element(doc, 'h2', t('signIn.title')), entry, button(doc, t('signIn.again'), askPhone), line);
  };

  askPhone();
  return root;
}
