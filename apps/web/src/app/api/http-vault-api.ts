import { inject, Injectable } from '@angular/core';
import { ApiClient } from './api-client';
import { ApiError } from './api-error';
import { Balance, PassbookEntry, Sip, SipRequest } from './types';
import type { VaultApi } from './vault-api';

/** The customer's balance, passbook and savings plans from the api. */
@Injectable({ providedIn: 'root' })
export class HttpVaultApi implements VaultApi {
  private readonly api = inject(ApiClient);

  balance(): Promise<Balance> {
    return this.api.call<Balance>('GET', '/v1/wallet/balance');
  }

  passbook(before?: string): Promise<PassbookEntry[]> {
    const query = before ? `?before=${encodeURIComponent(before)}` : '';
    return this.api.call<{ entries: PassbookEntry[] }>('GET', `/v1/wallet/passbook${query}`).then((r) => r.entries);
  }

  /** Paying online needs the gateway checkout, which the web app does not have yet. */
  purchase(): Promise<{ balance: Balance }> {
    return Promise.reject(new ApiError(501, 'route_missing'));
  }

  sips(): Promise<Sip[]> {
    return this.api.call<{ sips: Sip[] }>('GET', '/v1/sips').then((r) => r.sips);
  }

  createSip(req: SipRequest, idempotencyKey: string): Promise<Sip> {
    return this.api.call<Sip>('POST', '/v1/sips', req, true, { 'Idempotency-Key': idempotencyKey });
  }

  pauseSip(uuid: string): Promise<Sip> {
    return this.change(uuid, 'pause');
  }

  resumeSip(uuid: string): Promise<Sip> {
    return this.change(uuid, 'resume');
  }

  cancelSip(uuid: string): Promise<Sip> {
    return this.change(uuid, 'cancel');
  }

  private change(uuid: string, action: 'pause' | 'resume' | 'cancel'): Promise<Sip> {
    return this.api.call<Sip>('POST', `/v1/sips/${encodeURIComponent(uuid)}/${action}`, {});
  }
}
