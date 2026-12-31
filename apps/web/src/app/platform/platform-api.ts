import { HttpClient, HttpHeaders } from '@angular/common/http';
import { inject, Injectable } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { API_BASE_URL, toApiError } from '../api/api-client';
import { ApiError } from '../api/api-error';
import { ProviderConfig, ProviderKind } from '../staff/integrations-types';
import { Enrollment } from '../staff/staff-types';
import { PlatformAuthService } from './platform-auth.service';
import {
  AuditEntry, ImpersonationGrant, Onboarding, Page, PageVersion, Plan, PlatformAccount, PlatformMe, PlatformMfaStep, PlatformRole,
  PlatformSession, PlatformTicket, TenantRecord, TenantStatus, TermsVersion, TicketStatus,
} from './types';

const BASE = '/platform/v1';
const id = encodeURIComponent;
const tenant = (uuid: string) => `/tenants/${id(uuid)}`;
const ticket = (uuid: string) => `/support/tickets/${id(uuid)}`;
const query = (q: Record<string, string>) => {
  const s = new URLSearchParams(Object.entries(q).filter(([, v]) => v)).toString();
  return s ? `?${s}` : '';
};

/** Every `/platform/v1` route. None of them is tenant scoped: a route about a tenant names it. */
@Injectable({ providedIn: 'root' })
export class PlatformApi {
  private readonly http = inject(HttpClient);
  private readonly base = inject(API_BASE_URL);
  private readonly auth = inject(PlatformAuthService);

  /** A password never opens a session: it answers with the second step that is still needed. */
  login(email: string, password: string): Promise<PlatformMfaStep> {
    return this.call('POST', '/auth/login', { email, password });
  }

  async verifyCode(mfaToken: string, code: string, recovery: boolean): Promise<void> {
    const body = { mfa_token: mfaToken, [recovery ? 'recovery_code' : 'code']: code };
    this.auth.set(await this.call<PlatformSession>('POST', '/auth/login/totp', body));
  }

  setupSecondStep(mfaToken: string): Promise<Enrollment> {
    return this.call('POST', '/auth/login/totp/setup', { mfa_token: mfaToken });
  }

  /** The first code turns the second step on, signs in and returns the recovery codes, once. */
  async confirmSecondStep(mfaToken: string, code: string): Promise<string[]> {
    const s = await this.call<PlatformSession>('POST', '/auth/login/totp/confirm', { mfa_token: mfaToken, code });
    this.auth.set(s);
    return s.recovery_codes ?? [];
  }

  me(): Promise<PlatformMe> {
    return this.call('GET', '/auth/me');
  }

  async logout(): Promise<void> {
    try {
      await this.call('POST', '/auth/logout', {});
    } catch {
      /* signing out locally is enough */
    } finally {
      this.auth.clear();
    }
  }

  reverify(code: string): Promise<{ reverified_until: string }> {
    return this.call('POST', '/auth/reverify', { code });
  }

  /** Ends the account's other sessions. Needs a fresh authenticator code. */
  changePassword(current: string, next: string): Promise<void> {
    return this.call('POST', '/auth/password', { current_password: current, new_password: next });
  }

  /** The temporary password is in this answer and nowhere else. */
  resetPassword(uuid: string): Promise<{ temporary_password: string }> {
    return this.call('POST', `/admins/${id(uuid)}/password-reset`, {});
  }

  audit(after = ''): Promise<Page<AuditEntry>> {
    return this.call('GET', `/audit${query({ after })}`);
  }

  admins(after = ''): Promise<Page<PlatformAccount>> {
    return this.call('GET', `/admins${query({ after })}`);
  }

  createAdmin(email: string, role: PlatformRole, password: string): Promise<PlatformAccount> {
    return this.call('POST', '/admins', { email, role, password });
  }

  setAdminActive(uuid: string, active: boolean): Promise<void> {
    return this.call('PATCH', `/admins/${id(uuid)}`, { active });
  }

  terms(): Promise<Page<TermsVersion>> {
    return this.call('GET', '/terms');
  }

  publishTerms(version: string, url: string): Promise<TermsVersion> {
    return this.call('POST', '/terms', { version, body_url: url });
  }

  tenants(after = ''): Promise<Page<TenantRecord>> {
    return this.call('GET', `/tenants${query({ after })}`);
  }

  onboard(body: Onboarding): Promise<TenantRecord> {
    return this.call('POST', '/tenants', body);
  }

  tenant(uuid: string): Promise<TenantRecord> {
    return this.call('GET', tenant(uuid));
  }

  setStatus(uuid: string, status: TenantStatus, exportUntil: string): Promise<TenantRecord> {
    const body = status === 'lapsed' ? { status, export_until: exportUntil } : { status };
    return this.call('PUT', `${tenant(uuid)}/status`, body);
  }

  setPlan(uuid: string, plan: Plan): Promise<TenantRecord> {
    return this.call('PUT', `${tenant(uuid)}/plan`, { plan });
  }

  setPlatformDefault(uuid: string, enabled: boolean): Promise<TenantRecord> {
    return this.call('PUT', `${tenant(uuid)}/platform-default`, { enabled });
  }

  rename(uuid: string, name: string): Promise<TenantRecord> {
    return this.call('PUT', `${tenant(uuid)}/name`, { name });
  }

  addDomain(uuid: string, domain: string): Promise<TenantRecord> {
    return this.call('POST', `${tenant(uuid)}/domains`, { domain });
  }

  verifyDomain(uuid: string, domain: string): Promise<TenantRecord> {
    return this.call('POST', `${tenant(uuid)}/domains/${id(domain)}/verify`, {});
  }

  setPrimaryDomain(uuid: string, domain: string): Promise<TenantRecord> {
    return this.call('PUT', `${tenant(uuid)}/domains/${id(domain)}/primary`, {});
  }

  removeDomain(uuid: string, domain: string): Promise<TenantRecord> {
    return this.call('DELETE', `${tenant(uuid)}/domains/${id(domain)}`);
  }

  impersonate(uuid: string, reason: string): Promise<ImpersonationGrant> {
    return this.call('POST', `${tenant(uuid)}/impersonations`, { reason });
  }

  endImpersonation(uuid: string): Promise<void> {
    return this.call('DELETE', `/impersonations/${id(uuid)}`);
  }

  pageConfig(uuid: string): Promise<PageVersion> {
    return this.call('GET', `${tenant(uuid)}/page-config`);
  }

  savePageConfig(uuid: string, base: number, config: unknown): Promise<PageVersion> {
    return this.call('PUT', `${tenant(uuid)}/page-config`, { base_version: base, config });
  }

  pageVersions(uuid: string): Promise<PageVersion[]> {
    return this.call<Page<PageVersion>>('GET', `${tenant(uuid)}/page-config/versions`).then((r) => r.items);
  }

  pageVersion(uuid: string, version: number): Promise<PageVersion> {
    return this.call('GET', `${tenant(uuid)}/page-config/versions/${version}`);
  }

  restorePageVersion(uuid: string, version: number, base: number): Promise<PageVersion> {
    return this.call('POST', `${tenant(uuid)}/page-config/versions/${version}/restore`, { base_version: base });
  }

  providerConfigs(uuid: string): Promise<ProviderConfig[]> {
    return this.call<Page<ProviderConfig>>('GET', `${tenant(uuid)}/provider-configs`).then((r) => r.items);
  }

  setProviderConfig(uuid: string, kind: ProviderKind, provider: string, credentials: Record<string, string>): Promise<ProviderConfig> {
    return this.call('PUT', `${tenant(uuid)}/provider-configs/${kind}`, { provider, credentials });
  }

  revokeProviderConfig(uuid: string, kind: ProviderKind): Promise<ProviderConfig> {
    return this.call('DELETE', `${tenant(uuid)}/provider-configs/${kind}`);
  }

  tickets(filter: { status: string; tenant: string; after: string }): Promise<Page<PlatformTicket>> {
    return this.call('GET', `/support/tickets${query(filter)}`);
  }

  ticket(uuid: string): Promise<PlatformTicket> {
    return this.call('GET', ticket(uuid));
  }

  replyTicket(uuid: string, body: string, key: string): Promise<PlatformTicket> {
    return this.call('POST', `${ticket(uuid)}/replies`, { body }, { 'Idempotency-Key': key });
  }

  moveTicket(uuid: string, status: TicketStatus): Promise<PlatformTicket> {
    return this.call('POST', `${ticket(uuid)}/status`, { status });
  }

  /** `unauthorized` means the session is gone. A wrong code is a 401 too, and keeps it. */
  private async call<T>(method: string, path: string, body?: unknown, extra: Record<string, string> = {}): Promise<T> {
    const token = this.auth.token();
    const headers = new HttpHeaders(token && !path.startsWith('/auth/login') ? { ...extra, Authorization: `Bearer ${token}` } : extra);
    try {
      return await firstValueFrom(this.http.request<T>(method, this.base + BASE + path, { body, headers }));
    } catch (e) {
      const err = toApiError(e);
      if (err instanceof ApiError && err.status === 401 && err.code === 'unauthorized') this.auth.clear();
      throw err;
    }
  }
}
