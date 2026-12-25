import { Metal } from './staff-types';

export interface CustomerMatch {
  uuid: string;
  name_masked: string;
  phone_masked: string;
  kyc_tier: 'none' | 'full';
}

export interface AddCustomerRequest {
  phone: string;
  first_name: string;
  last_name: string;
}

/** A number with an account answers with it; a new one gets a code, which confirms the request. */
export type AddCustomerAnswer =
  | { status: 'existing'; customer: CustomerMatch }
  | { status: 'code_sent'; request_uuid: string; expires_at: string };

export interface AddedCustomer {
  status: 'added' | 'existing';
  customer: CustomerMatch;
}

export interface CounterCreditRequest {
  customer_uuid: string;
  metal: Metal;
  amount_paise: number;
  discount_paise: number;
}

export interface CounterCredit {
  uuid: string;
  status: 'pending' | 'confirmed' | 'cancelled' | 'expired';
  customer_uuid: string;
  metal: Metal;
  amount_paise: number;
  discount_paise: number;
  payable_paise: number;
  quantity_mg: number;
  rate_paise_g: number;
  expires_at: string;
  created_at: string;
  transaction_uuid?: string;
  balance_mg?: number;
}

export interface QueueItem {
  uuid: string;
  status: 'requested' | 'accepted';
  metal: Metal;
  quantity_mg: number;
  payout_type: 'cash' | 'coin' | 'ornament_rebate';
  customer_uuid: string;
  customer_name: string;
  customer_phone: string;
  created_at: string;
  expires_at: string;
  on_hold: boolean;
}

export interface WithdrawalResult {
  uuid: string;
  status: string;
  metal: Metal;
  quantity_mg: number;
  payout_type: string;
  transaction_uuid?: string;
  balance_mg?: number;
}
