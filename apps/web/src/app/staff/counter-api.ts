import { inject, Injectable } from '@angular/core';
import { newKey } from '../core/shared';
import { CounterCredit, CounterCreditRequest, QueueItem, WithdrawalResult } from './counter-types';
import { StaffApi } from './staff-api';

/** Counter credits and withdrawals. Every write carries an idempotency key. */
@Injectable({ providedIn: 'root' })
export class CounterApi {
  private readonly staff = inject(StaffApi);
  /** Keys of writes that have not succeeded yet: sending the same thing again reuses the key. */
  private readonly keys = new Map<string, string>();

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
    const result = await this.staff.call<T>('POST', path, body, { 'Idempotency-Key': key });
    this.keys.delete(attempt);
    return result;
  }
}
