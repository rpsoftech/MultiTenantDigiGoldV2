import { HttpClient, HttpErrorResponse, HttpHeaders } from '@angular/common/http';
import { inject, Injectable } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { API_BASE_URL, toApiError } from '../api/api-client';
import { ApiError } from '../api/api-error';
import { ActingSession } from './acting.service';
import { StaffAuthService } from './staff-auth.service';
import { Enrollment, Metal, MfaStep, PricingSettings, PricingValues, StaffTokens } from './staff-types';

/** Staff sign in and the shop owner's settings. The tenant is the domain: no call names one. */
@Injectable({ providedIn: 'root' })
export class StaffApi {
  private readonly http = inject(HttpClient);
  private readonly base = inject(API_BASE_URL);
  private readonly auth = inject(StaffAuthService);
  private readonly acting = inject(ActingSession);

  /** A correct password answers with tokens, or with the second step that is still needed. */
  async login(email: string, password: string): Promise<StaffTokens | MfaStep> {
    const r = await this.send<StaffTokens | MfaStep>('POST', '/v1/auth/staff/login', { email, password }, false);
    if (!('mfa' in r)) this.auth.set(r);
    return r;
  }

  /** Always answers the same, whether or not the shop has such an account. */
  requestPasswordReset(email: string): Promise<void> {
    return this.send<void>('POST', '/v1/auth/staff/password/forgot', { email }, false);
  }

  resetPassword(token: string, next: string): Promise<void> {
    return this.send<void>('POST', '/v1/auth/staff/password/reset', { token, new_password: next }, false);
  }

  async verifyCode(mfaToken: string, code: string, recovery: boolean): Promise<void> {
    const body = { mfa_token: mfaToken, [recovery ? 'recovery_code' : 'code']: code };
    this.auth.set(await this.send<StaffTokens>('POST', '/v1/auth/staff/login/totp', body, false));
  }

  setupSecondStep(mfaToken: string): Promise<Enrollment> {
    return this.send<Enrollment>('POST', '/v1/auth/staff/login/totp/setup', { mfa_token: mfaToken }, false);
  }

  /** The first code turns the second step on, signs in and returns the recovery codes, once. */
  async confirmSecondStep(mfaToken: string, code: string): Promise<string[]> {
    const t = await this.send<StaffTokens>('POST', '/v1/auth/staff/login/totp/confirm', { mfa_token: mfaToken, code }, false);
    this.auth.set(t);
    return t.recovery_codes ?? [];
  }

  async logout(): Promise<void> {
    try {
      await this.call('POST', '/v1/auth/logout', {});
    } catch {
      /* signing out locally is enough */
    } finally {
      this.auth.clear();
    }
  }

  /** The server signs every other session of this account out and keeps this one. */
  changePassword(current: string, next: string): Promise<void> {
    return this.call<void>('POST', '/v1/auth/staff/password', { current_password: current, new_password: next });
  }

  pricing(): Promise<PricingSettings[]> {
    return this.call<{ items: PricingSettings[] }>('GET', '/v1/admin/pricing').then((r) => r.items);
  }

  /** `base` is `updated_at` of the settings the change was made from, null for a metal that has none. */
  savePricing(metal: Metal, base: string | null, values: PricingValues): Promise<PricingSettings> {
    return this.call<PricingSettings>('PUT', `/v1/admin/pricing/${metal}`, { base_updated_at: base, ...values });
  }

  /** A signed in call, also for the other staff screens. A 401 refreshes the tokens once and retries, then signs out. */
  async call<T>(method: string, path: string, body?: unknown, extra?: Record<string, string>): Promise<T> {
    return this.retrying(() => this.send<T>(method, path, body, true, extra));
  }

  /** Like `call` for a GET that answers with a text file, not JSON. */
  text(path: string): Promise<string> {
    return this.retrying(() => this.sendText(path));
  }

  /** Runs a signed in request with the same answer to a 401 as `call`, also for a screen's own requests. */
  async retrying<T>(request: () => Promise<T>): Promise<T> {
    try {
      return await request();
    } catch (e) {
      // A platform user acting as the shop is the owner, so a refusal means the action is not open to them.
      if (e instanceof ApiError && e.status === 403 && e.code === 'forbidden' && this.acting.engaged()) {
        throw new ApiError(403, 'acting_refused');
      }
      if (!(e instanceof ApiError) || e.status !== 401) throw e;
      if (await this.refresh()) return request();
      this.auth.clear();
      throw e;
    }
  }

  /** Calls that fail together share one refresh: a second one would spend an already used token. */
  private refreshInFlight: Promise<boolean> | null = null;

  private refresh(): Promise<boolean> {
    this.refreshInFlight ??= this.doRefresh().finally(() => (this.refreshInFlight = null));
    return this.refreshInFlight;
  }

  private async doRefresh(): Promise<boolean> {
    const refresh_token = this.auth.refreshToken();
    if (!refresh_token) return false;
    try {
      this.auth.set(await this.send<StaffTokens>('POST', '/v1/auth/refresh', { refresh_token }, false));
      return true;
    } catch (e) {
      // Only a refused refresh token ends the session. No answer or a 5xx says nothing about it.
      if (e instanceof ApiError && e.status === 401) return false;
      throw e;
    }
  }

  private headers(authed: boolean, extra: Record<string, string> = {}): HttpHeaders {
    const token = this.auth.accessToken();
    return new HttpHeaders(authed && token ? { ...extra, Authorization: `Bearer ${token}` } : extra);
  }

  private async sendText(path: string): Promise<string> {
    try {
      return await firstValueFrom(this.http.get(this.base + path, { responseType: 'text', headers: this.headers(true) }));
    } catch (e) {
      // The error body of a text request is text too: read it, so the screen still learns the code.
      if (e instanceof HttpErrorResponse && typeof e.error === 'string') {
        throw toApiError(new HttpErrorResponse({ status: e.status, headers: e.headers, error: parsed(e.error) }));
      }
      throw toApiError(e);
    }
  }

  private async send<T>(method: string, path: string, body: unknown, authed: boolean, extra?: Record<string, string>): Promise<T> {
    const headers = this.headers(authed, extra);
    try {
      return await firstValueFrom(this.http.request<T>(method, this.base + path, { body, headers }));
    } catch (e) {
      throw toApiError(e);
    }
  }
}

function parsed(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}
