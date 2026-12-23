import { inject, Injectable, InjectionToken } from '@angular/core';
import { ApiError } from './api-error';
import { HttpVaultApi } from './http-vault-api';
import { Balance, PassbookEntry, Quote, Sip, SipRequest } from './types';

/**
 * The customer's wallet and savings plans, and buying with a locked quote. The screens are built against this
 * interface. Buying online is not wired yet: it answers `route_missing` and the screen says it is not available.
 */
export interface VaultApi {
  balance(): Promise<Balance>;
  /** Newest first. `before` is the uuid of the last entry already shown. */
  passbook(before?: string): Promise<PassbookEntry[]>;
  purchase(quote: Quote, idempotencyKey: string): Promise<{ balance: Balance }>;
  sips(): Promise<Sip[]>;
  createSip(req: SipRequest, idempotencyKey: string): Promise<Sip>;
  pauseSip(uuid: string): Promise<Sip>;
  resumeSip(uuid: string): Promise<Sip>;
  cancelSip(uuid: string): Promise<Sip>;
}

const missing = () => Promise.reject(new ApiError(501, 'route_missing'));

@Injectable({ providedIn: 'root' })
export class UnavailableVaultApi implements VaultApi {
  balance = missing;
  passbook = missing;
  purchase = missing;
  sips = missing;
  createSip = missing;
  pauseSip = missing;
  resumeSip = missing;
  cancelSip = missing;
}

export const VAULT_API = new InjectionToken<VaultApi>('VAULT_API', {
  providedIn: 'root',
  factory: () => inject(HttpVaultApi),
});
