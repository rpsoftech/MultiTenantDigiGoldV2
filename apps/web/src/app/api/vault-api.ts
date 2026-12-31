import { inject, Injectable, InjectionToken } from '@angular/core';
import { ApiError } from './api-error';
import { HttpVaultApi } from './http-vault-api';
import { Balance, PassbookEntry, PaymentProof, Purchase, PurchaseRequest, Sip, SipRequest } from './types';

/**
 * The customer's wallet, savings plans and online purchases. The screens are built against this interface.
 */
export interface VaultApi {
  balance(): Promise<Balance>;
  /** Newest first. `before` is the uuid of the last entry already shown. */
  passbook(before?: string): Promise<PassbookEntry[]>;
  createPurchase(req: PurchaseRequest, idempotencyKey: string): Promise<Purchase>;
  getPurchase(uuid: string): Promise<Purchase>;
  confirmPurchase(uuid: string, proof: PaymentProof): Promise<Purchase>;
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
  createPurchase = missing;
  getPurchase = missing;
  confirmPurchase = missing;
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
