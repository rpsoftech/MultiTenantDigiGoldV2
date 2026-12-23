import { Injectable } from '@angular/core';
import { Balance, PassbookEntry, Quote, Sip, SipRequest } from './types';
import { VaultApi } from './vault-api';

/**
 * Demo data in memory for the development build. Only wired in when `isDevMode()` is
 * true (see `app.config.ts`); a production build uses the real client, which says "not available".
 */
@Injectable()
export class MockVaultApi implements VaultApi {
  // Stays in any bundle that contains this class. scripts/mock-guard.mjs looks for it.
  readonly marker = 'digigold-mock-data';
  private bal: Balance = { gold_mg: 2500, silver_mg: 0 };
  private rows: PassbookEntry[] = [
    { uuid: 'e1', kind: 'buy_counter', metal: 'gold', quantity_mg: 2500, amount_paise: 1500000, created_at: '2026-01-02T05:00:00Z' },
  ];
  private plans: Sip[] = [];

  async balance(): Promise<Balance> {
    return { ...this.bal };
  }
  async passbook(): Promise<PassbookEntry[]> {
    return [...this.rows];
  }
  async purchase(q: Quote): Promise<{ balance: Balance }> {
    const key = q.metal === 'gold' ? 'gold_mg' : 'silver_mg';
    this.bal = { ...this.bal, [key]: this.bal[key] + q.quantity_mg };
    return { balance: { ...this.bal } };
  }
  async sips(): Promise<Sip[]> {
    return [...this.plans];
  }
  async createSip(req: SipRequest): Promise<Sip> {
    const s: Sip = { uuid: `s${this.plans.length + 1}`, ...req, status: 'active' };
    this.plans.push(s);
    return s;
  }
  async pauseSip(uuid: string): Promise<Sip> {
    return this.setStatus(uuid, 'paused');
  }
  async resumeSip(uuid: string): Promise<Sip> {
    return this.setStatus(uuid, 'active');
  }
  async cancelSip(uuid: string): Promise<Sip> {
    return this.setStatus(uuid, 'cancelled');
  }
  private setStatus(uuid: string, status: Sip['status']): Sip {
    this.plans = this.plans.map((p) => (p.uuid === uuid ? { ...p, status } : p));
    return this.plans.find((p) => p.uuid === uuid)!;
  }
}
