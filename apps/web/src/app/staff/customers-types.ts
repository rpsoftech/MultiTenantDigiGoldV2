/** Shapes of the shop's customer and transaction routes in `api/openapi.yaml`. Money is paise, metal is milligrams. */
import type { Metal } from './staff-types';

export type KycTier = 'none' | 'full';
export type TransactionType = 'buy_online' | 'buy_counter' | 'sip_buy' | 'withdrawal' | 'adjustment';

export interface Page<T> {
  items: T[];
  /** Absent on the last page. */
  next_cursor?: string;
}

export interface CustomerRow {
  uuid: string;
  name: string;
  phone_masked: string;
  kyc_tier: KycTier;
  joined_at: string;
}

export interface CustomerView extends CustomerRow {
  kyc_verified_at?: string;
  /** Sent to the owner only. */
  email?: string;
  address?: string;
}

export interface CustomerFilter {
  name: string;
  phone: string;
  kyc_tier: KycTier | '';
  joined_from: string;
  joined_to: string;
}

export interface Balances {
  gold_mg: number;
  silver_mg: number;
}

export interface CustomerPlan {
  uuid: string;
  metal: Metal;
  amount_paise: number;
  frequency: 'daily' | 'weekly' | 'monthly';
  status: 'active' | 'paused' | 'cancelled';
  created_at: string;
}

export interface CustomerWithdrawal {
  uuid: string;
  status: 'requested' | 'accepted' | 'completed' | 'rejected' | 'expired';
  metal: Metal;
  quantity_mg: number;
  payout_type: 'cash' | 'coin' | 'ornament_rebate';
  created_at: string;
}

export interface TransactionFilter {
  from: string;
  to: string;
  type: TransactionType | '';
  metal: Metal | '';
  /** A customer's public id, or empty for everyone. */
  customer: string;
}

export interface ShopTransaction {
  uuid: string;
  type: TransactionType;
  metal: Metal;
  quantity_mg: number;
  /** Absent for a withdrawal, which is a weight. */
  amount_paise?: number;
  reversed: boolean;
  created_at: string;
  customer: { uuid: string; name: string; phone_masked: string };
}
