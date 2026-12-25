/** Shapes of the shop routes in `api/openapi.yaml`. Money is integer paise, metal is integer milligrams. */
import type { Metal } from './staff-types';

export interface Sum {
  count: number;
  amount_paise: number;
  gold_mg: number;
  silver_mg: number;
}

export interface Total {
  type: 'buy_online' | 'buy_counter' | 'sip_buy' | 'withdrawal' | 'adjustment';
  metal: Metal;
  count: number;
  amount_paise: number;
  quantity_mg: number;
  reversed_count: number;
}

export interface Period {
  from: string;
  to: string;
  purchases: Sum;
  by_type: Total[];
}

export type Metrics = Record<'today' | 'week' | 'month' | 'year', Period>;

export type SipStatus = 'active' | 'paused' | 'cancelled';

export interface SipFilter {
  status: SipStatus | '';
  failing: boolean;
}

export interface ShopSip {
  uuid: string;
  customer_name: string;
  customer_phone: string;
  metal: Metal;
  amount_paise: number;
  frequency: 'daily' | 'weekly' | 'monthly';
  run_time: string;
  status: SipStatus;
  failure_count: number;
  next_run_at?: string;
  last_outcome?: string;
}

export interface SipPage {
  items: ShopSip[];
  /** Empty on the last page. */
  next_before: string;
}

export interface SipDay {
  date: string;
  count: number;
  amount_paise: number;
  by_outcome: { outcome: string; count: number; amount_paise: number }[];
}

export interface SipSummary {
  today: SipDay;
  tomorrow: SipDay;
}

export type Role = 'owner' | 'counter_staff' | 'accountant';

export interface StaffMember {
  uuid: string;
  email: string;
  role: Role;
  active: boolean;
  two_factor: boolean;
  created_at: string;
}

export interface NewStaff {
  email: string;
  role: Role;
  password: string;
}

export interface StaffChange {
  role?: Role;
  active?: boolean;
  password?: string;
}

export interface ShopExport {
  uuid: string;
  kind: 'nightly' | 'on_demand';
  date: string;
  status: 'pending' | 'completed' | 'failed' | 'expired';
  size_bytes?: number;
  sha256?: string;
  failure_code?: string;
  created_at: string;
  expires_at: string;
}

export interface Reversal {
  transaction_uuid: string;
  entry_uuid: string;
  metal: 'gold' | 'silver';
  quantity_mg: number;
  balance_mg: number;
}

/** A sale's metal that the vendor has not sold to the shop yet. */
export interface VendorOrder {
  uuid: string;
  transaction_uuid: string;
  metal: Metal;
  quantity_mg: number;
  status: 'pending' | 'confirmed' | 'failed';
  attempts: number;
  error_code?: string;
  created_at: string;
}

export interface VendorCounts {
  waiting: number;
  failed: number;
}

export interface VendorOrderPage {
  items: VendorOrder[];
  counts: VendorCounts;
  next_cursor?: string;
}
