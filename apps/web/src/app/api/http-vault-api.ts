import { inject, Injectable } from '@angular/core';
import { ApiClient } from './api-client';
import { ApiError } from './api-error';
import { Balance, PassbookEntry, PaymentProof, Purchase, PurchaseRequest, Sip, SipRequest } from './types';
import type { VaultApi } from './vault-api';

/** The customer's balance, passbook, savings plans and online purchases from the api. */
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

  /**
   * A server that holds no shop credentials at all leaves the purchase routes out, so a 404 here means the same as a
   * shop without a gateway.
   */
  createPurchase(req: PurchaseRequest, idempotencyKey: string): Promise<Purchase> {
    return this.api.call<Purchase>('POST', '/v1/purchases', req, true, { 'Idempotency-Key': idempotencyKey }).catch((e) => {
      throw e instanceof ApiError && e.status === 404 ? new ApiError(404, 'payment_not_configured') : e;
    });
  }

  getPurchase(uuid: string): Promise<Purchase> {
    return this.api.call<Purchase>('GET', `/v1/purchases/${encodeURIComponent(uuid)}`);
  }

  confirmPurchase(uuid: string, proof: PaymentProof): Promise<Purchase> {
    return this.api.call<Purchase>('POST', `/v1/purchases/${encodeURIComponent(uuid)}/confirm`, proof);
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
