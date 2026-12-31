/** An error answer from the API, or a transport failure (status 0). */
export class ApiError extends Error {
  constructor(
    public readonly status: number,
    public readonly code: string,
    message = code,
    public readonly retryAfterSeconds?: number,
    /** The body, when the contract returns one with the error (for example a lapsed quote). */
    public readonly body?: unknown,
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

/** Translation key for an error. The API message text is never shown to the customer. */
export function errorKey(e: unknown): string {
  const code = e instanceof ApiError ? e.code : 'unknown';
  return ERROR_KEYS[code] ?? 'error.generic';
}

const ERROR_KEYS: Record<string, string> = {
  quote_expired: 'error.quoteExpired',
  payment_not_configured: 'error.paymentNotConfigured',
  payment_provider_unavailable: 'error.paymentsUnavailable',
  gateway_unavailable: 'error.gatewayDown',
  price_moved: 'error.priceMoved',
  bad_payment_proof: 'error.badPaymentProof',
  market_closed: 'error.marketClosed',
  stale_rate: 'error.ratesPaused',
  rates_unavailable: 'error.ratesPaused',
  otp_locked: 'error.otpLocked',
  rate_limited: 'error.rateLimited',
  invalid_otp: 'error.invalidOtp',
  invalid_phone: 'error.invalidPhone',
  insufficient_balance: 'error.insufficientBalance',
  below_minimum: 'error.belowMinimum',
  too_small: 'error.belowMinimum',
  over_limit: 'error.overLimit',
  over_order_limit: 'error.overOrderLimit',
  kyc_required: 'error.kycRequired',
  unauthorized: 'error.signedOut',
  route_missing: 'error.notAvailable',
  sip_not_available: 'error.notAvailable',
  network: 'error.network',
  invalid_credentials: 'error.invalidCredentials',
  invalid_code: 'error.invalidCode',
  two_factor_unavailable: 'error.twoFactorUnavailable',
  settings_changed: 'error.settingsChanged',
  invalid_settings: 'error.invalidSettings',
  forbidden: 'error.ownerOnly',
  acting_refused: 'error.actingRefused',
};
