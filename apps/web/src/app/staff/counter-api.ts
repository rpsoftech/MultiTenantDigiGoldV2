import { effect, inject, Injectable } from '@angular/core';
import { ApiError } from '../api/api-error';
import { newKey } from '../core/shared';
import { CLOSED_CODES } from './counter-errors';
import {
  AddCustomerAnswer, AddCustomerRequest, AddedCustomer, CounterCredit, CounterCreditRequest, CustomerMatch, QueueItem,
  WithdrawalResult,
} from './counter-types';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

/** Counter credits and withdrawals. Every write carries an idempotency key. */
@Injectable({ providedIn: 'root' })
export class CounterApi {
  private readonly staff = inject(StaffApi);
  /** Keys of writes whose outcome is not known: sending the same thing again reuses the key. */
  private readonly keys = new Map<string, string>();

  constructor() {
    const auth = inject(StaffAuthService);
    // Nothing of one sign in, codes included, is left for the next.
    effect(() => {
      if (!auth.signedIn()) this.keys.clear();
    });
  }

  /** A lookup, sent as a POST so the number stays out of URLs. */
  searchCustomer(phone: string): Promise<CustomerMatch> {
    return this.staff.call('POST', '/v1/admin/customers/search', { phone });
  }

  /** The first step of adding a walk-in customer. No money moves, so it carries no key: the phone number is unique. */
  addCustomer(req: AddCustomerRequest): Promise<AddCustomerAnswer> {
    return this.staff.call('POST', '/v1/counter/customers', req);
  }

  confirmCustomer(requestUuid: string, otp: string): Promise<AddedCustomer> {
    return this.staff.call('POST', `/v1/counter/customers/${encodeURIComponent(requestUuid)}/confirm`, { otp });
  }

  createCredit(req: CounterCreditRequest): Promise<CounterCredit> {
    return this.write('/v1/counter/credits', req);
  }

  credit(uuid: string): Promise<CounterCredit> {
    return this.staff.call('GET', `/v1/counter/credits/${encodeURIComponent(uuid)}`);
  }

  confirmCredit(uuid: string, otp: string): Promise<CounterCredit> {
    return this.write(`/v1/counter/credits/${encodeURIComponent(uuid)}/confirm`, { otp });
  }

  cancelCredit(uuid: string): Promise<CounterCredit> {
    return this.write(`/v1/counter/credits/${encodeURIComponent(uuid)}/cancel`);
  }

  queue(): Promise<{ items: QueueItem[]; more: boolean }> {
    return this.staff.call('GET', '/v1/admin/withdrawals');
  }

  accept(uuid: string): Promise<WithdrawalResult> {
    return this.write(`/v1/withdrawals/${encodeURIComponent(uuid)}/accept`);
  }

  complete(uuid: string, otp: string, note: string): Promise<WithdrawalResult> {
    return this.write(`/v1/withdrawals/${encodeURIComponent(uuid)}/complete`, { otp, note });
  }

  reject(uuid: string, reason: string): Promise<WithdrawalResult> {
    return this.write(`/v1/withdrawals/${encodeURIComponent(uuid)}/reject`, { reason });
  }

  private async write<T>(path: string, body?: unknown): Promise<T> {
    const attempt = path + JSON.stringify(body ?? null);
    const key = this.keys.get(attempt) ?? newKey();
    this.keys.set(attempt, key);
    try {
      const result = await this.staff.call<T>('POST', path, body, { 'Idempotency-Key': key });
      this.keys.delete(attempt);
      this.forgetClosed(path);
      return result;
    } catch (e) {
      if (refused(e)) this.keys.delete(attempt);
      if (e instanceof ApiError && CLOSED_CODES.includes(e.code)) this.forgetClosed(path);
      throw e;
    }
  }

  /** A closed request takes no more writes, so earlier attempts on it (and the codes in them) are dropped. */
  private forgetClosed(path: string): void {
    const closed = /^(.+\/)(confirm|cancel|complete|reject)$/.exec(path);
    if (!closed) return;
    for (const attempt of this.keys.keys()) if (attempt.startsWith(closed[1]!)) this.keys.delete(attempt);
  }
}

/** True when the server answered that nothing was done. After the others the write may still have happened. */
function refused(e: unknown): boolean {
  return e instanceof ApiError && e.status >= 400 && e.status < 500 && ![401, 408, 429].includes(e.status);
}
