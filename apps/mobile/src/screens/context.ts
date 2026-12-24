import { Api, ApiError, SignedOutError } from '../api';
import { button, element } from '../dom';
import { t } from '../i18n';
import { Intent } from '../intent';
import { PurchaseFlow } from '../purchase';

export interface Context {
  doc: Document;
  api: Api;
  intents: { sip: Intent; withdraw: Intent };
  purchase: PurchaseFlow;
  /** Called when the session has ended: the screen asks the customer to sign in again. */
  signedOut: () => void;
}

export type View = (context: Context) => HTMLElement;

const MESSAGES: Record<string, string> = {
  invalid_phone: 'error.phone',
  invalid_otp: 'error.code',
  rate_limited: 'error.rate',
  otp_send_failed: 'error.send',
  insufficient_balance: 'error.balance',
  sip_not_available: 'error.sipUnavailable',
  tenant_lapsed: 'error.lapsed',
  wrong_shop: 'error.wrongShop',
  no_answer: 'error.network',
  quote_expired: 'error.priceExpired',
  lock_expired: 'error.priceExpired',
  price_moved: 'error.priceMoved',
  market_closed: 'error.marketClosed',
  stale_rate: 'error.ratesPaused',
  rates_unavailable: 'error.ratesPaused',
  not_configured: 'error.ratesPaused',
  below_minimum: 'error.belowMinimum',
  too_small: 'error.belowMinimum',
  over_limit: 'error.overLimit',
  over_order_limit: 'error.overOrderLimit',
  kyc_required: 'error.kycRequired',
  payment_not_configured: 'error.paymentNotConfigured',
  payment_provider_unavailable: 'error.paymentsUnavailable',
  gateway_unavailable: 'error.gatewayDown',
  bad_payment_proof: 'error.badPaymentProof',
  checkout_failed: 'error.checkoutFailed',
};

export function message(error: unknown): string {
  const code = error instanceof ApiError ? error.code : '';
  return t(MESSAGES[code] ?? 'error.other');
}

/** True when the server may not have acted, or may act on the same key again: a retry must reuse the key. */
export function unsettled(error: unknown): boolean {
  return !(error instanceof ApiError) || error.status === 0 || error.status >= 500 || error.status === 408 || error.status === 429;
}

/** A customer screen under its heading. */
export function screen(doc: Document, titleKey: string, children: Node[]): HTMLElement {
  const node = element(doc, 'section', undefined, [element(doc, 'h2', t(titleKey)), ...children]);
  node.className = 'screen';
  return node;
}

/** A line that tells the customer what happened. */
export function notice(doc: Document) {
  const node = element(doc, 'p');
  node.setAttribute('role', 'status');
  return node;
}

/** Shows what went wrong in `into`, or leaves for the sign in when the session has ended. */
export function fail(context: Context, into: HTMLElement, error: unknown): void {
  if (error instanceof SignedOutError) {
    context.signedOut();
    return;
  }
  console.error(error instanceof Error ? error.message : error);
  into.textContent = message(error);
}

/** The latest load of each element, so that a slow earlier one cannot overwrite it. */
const latest = new WeakMap<HTMLElement, number>();

/** Fills `into` with what `load` makes, with a loading line meanwhile and another try when it fails. */
export async function fill(context: Context, into: HTMLElement, load: () => Promise<Node[]>): Promise<void> {
  const { doc } = context;
  const turn = (latest.get(into) ?? 0) + 1;
  latest.set(into, turn);
  into.replaceChildren(element(doc, 'p', t('common.loading')));
  try {
    const nodes = await load();
    if (latest.get(into) === turn) into.replaceChildren(...nodes);
  } catch (error) {
    if (latest.get(into) !== turn) return;
    const line = notice(doc);
    into.replaceChildren(line, button(doc, t('common.retry'), () => fill(context, into, load)));
    fail(context, line, error);
  }
}

/** A list the api answered with, under `key`. */
export function list<T>(answer: unknown, key: string): T[] {
  const items = (answer as Record<string, unknown> | null)?.[key];
  if (!Array.isArray(items)) throw new ApiError(0, 'bad_answer');
  return items as T[];
}
