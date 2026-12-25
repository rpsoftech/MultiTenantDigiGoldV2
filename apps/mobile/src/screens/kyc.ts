import { ApiError } from '../api';
import { button, element, field, form } from '../dom';
import { when } from '../format';
import { t } from '../i18n';
import { Context, fail, fill, notice, screen, unsettled, View } from './context';

interface Attempt {
  status: string;
  pan_masked: string;
  failure_code?: string;
  created_at: string;
}

interface Status {
  tier: 'none' | 'full';
  pan_masked?: string;
  aadhaar_last4?: string;
  latest?: Attempt;
}

interface Terms {
  version: string;
  body_url: string;
}

const PAN = /^[A-Z]{5}[0-9]{4}[A-Z]$/;

/** Why an attempt did not pass. A code not named here gets the general text. */
const FAILURES: Record<string, string> = {
  name_mismatch: 'kyc.failure.name_mismatch',
  profile_incomplete: 'kyc.failure.profile_incomplete',
  invalid_pan: 'kyc.failure.invalid_pan',
  provider_unavailable: 'kyc.failure.provider_unavailable',
  timeout: 'kyc.failure.provider_unavailable',
};

/** Why the server would not start or show a check. */
const REFUSALS: Record<string, string> = {
  bad_request: 'error.invalidPan',
  already_verified: 'error.alreadyVerified',
  in_progress: 'error.kycInProgress',
  idempotency_key_reused: 'error.kycSubmitAgain',
  no_terms: 'error.noTerms',
  kyc_unavailable: 'error.kycUnavailable',
  name_mismatch: 'kyc.failure.name_mismatch',
  profile_incomplete: 'kyc.failure.profile_incomplete',
  too_many_attempts: 'error.kycTooMany',
};

/** A server with no identity provider has no KYC routes at all. */
function read(context: Context, path: string): Promise<unknown> {
  return context.api.authed(path).catch((error) => {
    const absent = error instanceof ApiError && error.status === 404 && error.code !== 'no_terms';
    throw absent ? new ApiError(404, 'kyc_unavailable') : error;
  });
}

function explain(context: Context, into: HTMLElement, error: unknown): void {
  const key = error instanceof ApiError ? REFUSALS[error.code] : undefined;
  if (key) into.textContent = t(key);
  else fail(context, into, error);
}

/** The link of the terms. Only a web address is ever linked. */
function terms(context: Context, found: Terms): Node {
  const { doc, api } = context;
  const url = new URL(found.body_url, api.url('/'));
  const label = `${t('kyc.terms')} ${found.version}`;
  if (url.protocol !== 'https:' && url.protocol !== 'http:') return element(doc, 'p', label);
  const link = element(doc, 'a', label);
  link.href = url.href;
  link.target = '_blank';
  link.rel = 'noopener';
  return element(doc, 'p', undefined, [link]);
}

/**
 * The PAN is in the input until it is sent and nowhere else: the box is emptied before the request leaves, the
 * idempotency key is made from the terms version alone, and only the server's masked value is shown.
 */
function entry(context: Context, found: Terms, line: HTMLElement, reload: () => void): Node {
  const { doc, api, intents } = context;
  const pan = field(doc, 'pan', 'kyc.pan', {
    maxlength: '10',
    autocomplete: 'off',
    autocapitalize: 'characters',
    autocorrect: 'off',
    spellcheck: 'false',
  });
  const consent = field(doc, 'consent', 'kyc.consent', { type: 'checkbox' });
  // The box before its text.
  consent.label.prepend(consent.input);
  return form(doc, [pan.label, terms(context, found), consent.label], t('kyc.verify'), async () => {
    line.textContent = '';
    const value = pan.input.value.trim().toUpperCase();
    if (!PAN.test(value)) {
      line.textContent = t('error.invalidPan');
      return;
    }
    if (!consent.input.checked) {
      line.textContent = t('error.consentNeeded');
      return;
    }
    const key = intents.kyc.keyFor(found.version);
    pan.input.value = '';
    try {
      await api.authed('/v1/kyc/verifications', { method: 'POST', body: { pan: value, terms_version: found.version, consent: true }, key });
      intents.kyc.done();
    } catch (error) {
      // With no answer the attempt may still exist, so the next try keeps the key. An answer ends it.
      const unknown = unsettled(error);
      if (!unknown) intents.kyc.done();
      explain(context, line, error);
      if (unknown) return;
    }
    reload();
  });
}

export const kyc: View = (context) => {
  const { doc } = context;
  const body = element(doc, 'div');
  // Outside the body, so that a reload does not wipe what was just said.
  const line = notice(doc);

  const load = async (): Promise<Node[]> => {
    let status: Status;
    let found: Terms | null = null;
    try {
      status = (await read(context, '/v1/kyc')) as Status;
      if (status?.tier !== 'none' && status?.tier !== 'full') throw new ApiError(0, 'bad_answer');
      if (status.tier !== 'full') found = (await read(context, '/v1/kyc/terms')) as Terms;
    } catch (error) {
      const key = error instanceof ApiError ? REFUSALS[error.code] : undefined;
      if (key) return [element(doc, 'p', t(key))];
      throw error;
    }
    const nodes: Node[] = [element(doc, 'p', t(`kyc.tier.${status.tier}`))];
    if (status.pan_masked) nodes.push(element(doc, 'p', `${t('kyc.pan')}: ${status.pan_masked}`));
    if (status.aadhaar_last4) nodes.push(element(doc, 'p', `${t('kyc.aadhaarLast4')}: ${status.aadhaar_last4}`));
    if (status.tier === 'full') {
      nodes.push(button(doc, t('kyc.toBuy'), () => context.go('buy')));
      return nodes;
    }
    const latest = status.latest;
    if (latest) {
      nodes.push(
        element(doc, 'p', `${t('kyc.latest')}: ${t(`kyc.status.${latest.status}`)} · ${latest.pan_masked} · ${when(latest.created_at)}`),
      );
      if (latest.status === 'rejected' || latest.status === 'failed') {
        nodes.push(element(doc, 'p', t(FAILURES[latest.failure_code ?? ''] ?? 'kyc.failure.other')));
      }
      if (latest.status === 'pending') nodes.push(button(doc, t('kyc.check'), () => reload()));
    }
    if (found) nodes.push(entry(context, found, line, () => reload()));
    return nodes;
  };
  const reload = () => void fill(context, body, load);

  reload();
  // The name checked against the PAN is the one in the profile.
  return screen(doc, 'kyc.title', [body, line, button(doc, t('kyc.toProfile'), () => context.go('profile'))]);
};
