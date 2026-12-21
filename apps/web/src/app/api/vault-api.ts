import { inject, Injectable, InjectionToken } from '@angular/core';
import { ApiError } from './api-error';
import { Balance, PassbookEntry, Quote, Sip, SipRequest } from './types';

/**
 * The customer routes that are not in `api/openapi.yaml` yet:
 *  - wallet balance
 *  - passbook (transaction history)
 *  - buying with a locked quote (the online purchase)
 *  - SIP create and list
 * The screens are built against this interface. Until the routes exist the real implementation
 * answers `route_missing` and the screens say the feature is not available. No path is invented.
 */
export interface VaultApi {
  balance(): Promise<Balance>;
  passbook(): Promise<PassbookEntry[]>;
  purchase(quote: Quote, idempotencyKey: string): Promise<{ balance: Balance }>;
  sips(): Promise<Sip[]>;
  createSip(req: SipRequest, idempotencyKey: string): Promise<Sip>;
}

const missing = () => Promise.reject(new ApiError(501, 'route_missing'));

@Injectable({ providedIn: 'root' })
export class UnavailableVaultApi implements VaultApi {
  balance = missing;
  passbook = missing;
  purchase = missing;
  sips = missing;
  createSip = missing;
}

export const VAULT_API = new InjectionToken<VaultApi>('VAULT_API', {
  providedIn: 'root',
  factory: () => inject(UnavailableVaultApi),
});
