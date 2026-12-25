import { ApiError } from '../api';
import { button, element } from '../dom';
import { t } from '../i18n';
import { Context, fail, notice } from './context';

/**
 * Saves a document as a PDF. The server signs a short lived link, which the phone's browser opens and downloads; each
 * press asks for a new one.
 */
export function pdfLink(context: Context, kind: 'invoices' | 'statements', uuid: string): Node {
  const { doc, api } = context;
  const answer = element(doc, 'div');
  const line = notice(doc);
  const ask = button(doc, t('documents.pdf'), async () => {
    if (ask.disabled) return;
    ask.disabled = true;
    line.textContent = '';
    answer.replaceChildren();
    try {
      const made = (await api.authed(`/v1/${kind}/${encodeURIComponent(uuid)}/download-link`, { method: 'POST', body: {} })) as {
        url?: unknown;
      };
      // Only a document of this shop is ever opened.
      if (typeof made?.url !== 'string' || !made.url.startsWith('/v1/documents/')) throw new ApiError(0, 'bad_answer');
      const link = element(doc, 'a', t('documents.download'));
      link.href = api.url(made.url);
      link.target = '_blank';
      link.rel = 'noopener';
      answer.replaceChildren(link);
    } catch (error) {
      if (error instanceof ApiError && error.code === 'links_unavailable') line.textContent = t('error.linksUnavailable');
      else fail(context, line, error);
    } finally {
      ask.disabled = false;
    }
  });
  return element(doc, 'div', undefined, [ask, answer, line]);
}
