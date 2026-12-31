/** Error codes that mean something of their own at the counter. A 410 arrives as `quote_expired`. */
export const COUNTER_ERRORS: Record<string, string> = {
  customer_not_found: 'counter.error.customerNotFound',
  not_configured: 'counter.error.notConfigured',
  bad_request: 'counter.error.badRequest',
  idempotency_key_reused: 'counter.error.keyReused',
  daily_cash_limit: 'counter.error.dailyCash',
  otp_send_failed: 'counter.error.sendFailed',
  not_found: 'counter.error.notFound',
  not_pending: 'counter.error.notPending',
  quote_expired: 'counter.error.expired',
  otp_locked: 'counter.error.locked',
  not_open: 'counter.error.notOpen',
  not_accepted: 'counter.error.notAccepted',
  on_hold: 'counter.error.onHold',
  insufficient_balance: 'counter.error.balance',
  kyc_required: 'counter.error.kyc',
  over_limit: 'counter.error.overLimit',
  over_order_limit: 'counter.error.overOrderLimit',
  forbidden: 'counter.error.forbidden',
};

/** Codes of the customer search. */
export const SEARCH_ERRORS: Record<string, string> = {
  customer_not_found: 'counter.error.phoneNotFound',
  invalid_phone: 'counter.error.phone',
  rate_limited: 'counter.error.searchLimit',
  forbidden: 'counter.error.forbidden',
};

/** Codes of the two steps that add a walk-in customer. A 410 arrives as `quote_expired`. */
export const ADD_ERRORS: Record<string, string> = {
  invalid_phone: 'counter.error.phone',
  bad_request: 'counter.error.badName',
  rate_limited: 'counter.error.addLimit',
  otp_send_failed: 'counter.error.sendFailed',
  quote_expired: 'counter.error.codeExpired',
  otp_locked: 'counter.error.codeLocked',
  tenant_lapsed: 'counter.error.lapsed',
  forbidden: 'counter.error.forbidden',
};

/** After these a walk-in code is of no more use. */
export const DEAD_CODES = ['quote_expired', 'otp_locked'];

/** After these the request is no longer what is on screen: read it again. */
export const CLOSED_CODES = ['not_found', 'not_pending', 'not_open', 'not_accepted', 'on_hold', 'quote_expired', 'otp_locked'];
