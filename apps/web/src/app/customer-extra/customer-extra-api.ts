import { inject, Injectable } from '@angular/core';
import { ApiClient } from '../api/api-client';
import { PurchasePage } from '../core/purchases';
import { CustomerProfile, Invoice, DownloadLink, KycAttempt, KycStatus, KycTerms, Statement } from './types';

const id = encodeURIComponent;

/** KYC, invoices and statements of the signed in customer. */
@Injectable({ providedIn: 'root' })
export class CustomerExtraApi {
  private readonly api = inject(ApiClient);

  profile(): Promise<CustomerProfile> {
    return this.api.call('GET', '/v1/profile');
  }

  saveProfile(profile: CustomerProfile): Promise<CustomerProfile> {
    return this.api.call('PUT', '/v1/profile', profile);
  }

  kyc(): Promise<KycStatus> {
    return this.api.call('GET', '/v1/kyc');
  }

  kycTerms(): Promise<KycTerms> {
    return this.api.call('GET', '/v1/kyc/terms');
  }

  /** The PAN is only passed through: nothing here keeps it. */
  verifyKyc(pan: string, termsVersion: string, key: string): Promise<KycAttempt> {
    const body = { pan, terms_version: termsVersion, consent: true };
    return this.api.call('POST', '/v1/kyc/verifications', body, true, { 'Idempotency-Key': key });
  }

  kycAttempt(uuid: string): Promise<KycAttempt> {
    return this.api.call('GET', `/v1/kyc/verifications/${id(uuid)}`);
  }

  purchases(cursor?: string): Promise<PurchasePage> {
    return this.api.call('GET', cursor ? `/v1/purchases?cursor=${id(cursor)}` : '/v1/purchases');
  }

  invoices(cursor?: string): Promise<{ items: Invoice[]; next_cursor?: string }> {
    return this.api.call('GET', cursor ? `/v1/invoices?cursor=${id(cursor)}` : '/v1/invoices');
  }

  invoice(uuid: string): Promise<Invoice> {
    return this.api.call('GET', `/v1/invoices/${id(uuid)}`);
  }

  issueInvoice(transactionUuid: string): Promise<Invoice> {
    return this.api.call('POST', '/v1/invoices', { transaction_uuid: transactionUuid });
  }

  statements(): Promise<Statement[]> {
    return this.api.call<{ items: Statement[] }>('GET', '/v1/statements').then((r) => r.items);
  }

  statement(uuid: string): Promise<Statement> {
    return this.api.call('GET', `/v1/statements/${id(uuid)}`);
  }

  issueStatement(month: string): Promise<Statement> {
    return this.api.call('POST', '/v1/statements', { month });
  }

  downloadLink(kind: 'invoices' | 'statements', uuid: string): Promise<DownloadLink> {
    return this.api.call('POST', `/v1/${kind}/${id(uuid)}/download-link`, {});
  }
}
