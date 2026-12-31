import { HttpClient, HttpErrorResponse, HttpHeaders } from '@angular/common/http';
import { inject, Injectable, InjectionToken } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { CustomerAuthService } from '../auth/customer-auth.service';
import { ApiError } from './api-error';
import { OtpIssued, Quote, QuoteRequest, Rate, Tokens, Withdrawal, WithdrawalRequest } from './types';

/** Origin of the API. Empty means same origin: the tenant is then identified by the domain. */
export const API_BASE_URL = new InjectionToken<string>('API_BASE_URL', { providedIn: 'root', factory: () => '' });

/** A price request that does not answer is given up, so the screen can say the price is old. */
export const RATES_TIMEOUT_MS = 8_000;

/**
 * Typed client for the routes that exist in `api/openapi.yaml`. Prices in every answer are the
 * server's and are passed through untouched.
 */
@Injectable({ providedIn: 'root' })
export class ApiClient {
  private readonly http = inject(HttpClient);
  private readonly base = inject(API_BASE_URL);
  private readonly auth = inject(CustomerAuthService);

  async rates(): Promise<Rate[]> {
    try {
      return (await firstValueFrom(this.http.get<{ rates: Rate[] }>(`${this.base}/v1/rates`, { timeout: RATES_TIMEOUT_MS }))).rates;
    } catch (e) {
      throw toApiError(e);
    }
  }

  createQuote(req: QuoteRequest): Promise<Quote> {
    return this.call<Quote>('POST', '/v1/quotes', req);
  }

  getQuote(uuid: string): Promise<Quote> {
    return this.call<Quote>('GET', `/v1/quotes/${encodeURIComponent(uuid)}`);
  }

  createWithdrawal(req: WithdrawalRequest, idempotencyKey: string): Promise<Withdrawal> {
    return this.call<Withdrawal>('POST', '/v1/withdrawals', req, true, { 'Idempotency-Key': idempotencyKey });
  }

  listWithdrawals(): Promise<Withdrawal[]> {
    return this.call<{ withdrawals: Withdrawal[] }>('GET', '/v1/withdrawals').then((r) => r.withdrawals);
  }

  requestOtp(phone: string): Promise<OtpIssued> {
    return this.call<OtpIssued>('POST', '/v1/auth/customer/otp/request', { phone }, false);
  }

  async verifyOtp(phone: string, otp: string): Promise<Tokens> {
    const t = await this.call<Tokens>('POST', '/v1/auth/customer/otp/verify', { phone, otp }, false);
    this.auth.set(t);
    return t;
  }

  async logout(): Promise<void> {
    try {
      await this.call<unknown>('POST', '/v1/auth/logout', {});
    } catch {
      /* signing out locally is enough */
    } finally {
      this.auth.clear();
    }
  }

  /** Send a request. A 401 on a signed-in call refreshes the tokens once and retries, and signs out if refused. */
  async call<T>(method: string, path: string, body?: unknown, authed = true, headers: Record<string, string> = {}): Promise<T> {
    try {
      return await this.send<T>(method, path, body, authed, headers);
    } catch (e) {
      if (authed && e instanceof ApiError && e.status === 401 && (await this.refresh())) {
        return this.send<T>(method, path, body, authed, headers);
      }
      if (authed && e instanceof ApiError && e.status === 401) this.auth.clear();
      throw e;
    }
  }

  /** Calls that fail together share one refresh: a second refresh would use a token the first already spent. */
  private refreshInFlight: Promise<boolean> | null = null;

  private refresh(): Promise<boolean> {
    this.refreshInFlight ??= this.doRefresh().finally(() => (this.refreshInFlight = null));
    return this.refreshInFlight;
  }

  private async doRefresh(): Promise<boolean> {
    const refresh_token = this.auth.refreshToken();
    if (!refresh_token) return false;
    try {
      this.auth.set(await this.send<Tokens>('POST', '/v1/auth/refresh', { refresh_token }, false, {}));
      return true;
    } catch (e) {
      // Only a refused refresh token ends the session. No answer or a 5xx says nothing about it.
      if (e instanceof ApiError && e.status === 401) return false;
      throw e;
    }
  }

  private async send<T>(method: string, path: string, body: unknown, authed: boolean, extra: Record<string, string>): Promise<T> {
    let headers = new HttpHeaders(extra);
    const token = this.auth.accessToken();
    if (authed && token) headers = headers.set('Authorization', `Bearer ${token}`);
    try {
      return await firstValueFrom(this.http.request<T>(method, this.base + path, { body, headers }));
    } catch (e) {
      throw toApiError(e);
    }
  }
}

export function toApiError(e: unknown): ApiError {
  if (!(e instanceof HttpErrorResponse)) return new ApiError(0, 'network');
  if (e.status === 0) return new ApiError(0, 'network');
  const retry = Number(e.headers?.get('Retry-After'));
  const retryAfter = Number.isFinite(retry) && retry > 0 ? retry : undefined;
  const err = (e.error as { error?: { code?: string; message?: string } } | null)?.error;
  // 410 on a quote carries the lapsed quote itself, not an error body.
  if (e.status === 410) return new ApiError(410, 'quote_expired', 'quote expired', retryAfter, e.error);
  return new ApiError(e.status, err?.code ?? 'unknown', err?.message, retryAfter);
}
