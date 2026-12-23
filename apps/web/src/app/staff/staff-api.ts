import { HttpClient, HttpHeaders } from '@angular/common/http';
import { inject, Injectable } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { API_BASE_URL, toApiError } from '../api/api-client';
import { ApiError } from '../api/api-error';
import { StaffAuthService } from './staff-auth.service';
import { Enrollment, Metal, MfaStep, PricingSettings, PricingValues, StaffTokens } from './staff-types';

/** Staff sign in and the shop owner's settings. The tenant is the domain: no call names one. */
@Injectable({ providedIn: 'root' })
export class StaffApi {
  private readonly http = inject(HttpClient);
  private readonly base = inject(API_BASE_URL);
  private readonly auth = inject(StaffAuthService);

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
  async call<T>(method: string, path: string, body?: unknown): Promise<T> {
    try {
      return await this.send<T>(method, path, body, true);
    } catch (e) {
      if (!(e instanceof ApiError) || e.status !== 401) throw e;
      if (await this.refresh()) return this.send<T>(method, path, body, true);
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
    } catch {
      return false;
    }
  }

  private async send<T>(method: string, path: string, body: unknown, authed: boolean): Promise<T> {
    const token = this.auth.accessToken();
    const headers = new HttpHeaders(authed && token ? { Authorization: `Bearer ${token}` } : {});
    try {
      return await firstValueFrom(this.http.request<T>(method, this.base + path, { body, headers }));
    } catch (e) {
      throw toApiError(e);
    }
  }
}
