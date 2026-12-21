/** Shapes of `api/openapi.yaml`. Money is integer paise, metal is integer milligrams. */
import type { Metal, PayoutType } from '@digigold/config-schema';

export type { Metal, PayoutType };

export interface Rate {
  metal: Metal;
  available: boolean;
  reason?: string;
  mode?: 'dynamic' | 'fixed';
  base_rate_paise_g?: number;
  margin_paise_g?: number;
  gst_paise_g?: number;
  final_rate_paise_g?: number;
}

export interface QuoteRequest {
  metal: Metal;
  amount_paise?: number;
  quantity_mg?: number;
}

export interface Quote {
  uuid: string;
  metal: Metal;
  mode: 'dynamic' | 'fixed';
  base_rate_paise_g: number;
  margin_paise_g: number;
  gst_paise_g: number;
  final_rate_paise_g: number;
  gst_bps: number;
  amount_paise: number;
  quantity_mg: number;
  created_at: string;
  expires_at: string;
  expired: boolean;
}

export interface WithdrawalRequest {
  metal: Metal;
  quantity_mg: number;
  payout_type: PayoutType;
}

export interface Withdrawal {
  uuid: string;
  status: 'requested' | 'accepted' | 'completed' | 'rejected' | 'expired';
  customer_uuid: string;
  metal: Metal;
  quantity_mg: number;
  payout_type: PayoutType;
  expires_at: string;
  created_at: string;
  completed_at?: string;
  value_paise?: number;
  otp?: string;
}

export interface OtpIssued {
  expires_in_seconds: number;
  resend_after_seconds: number;
}

export interface Tokens {
  token_type: 'Bearer';
  access_token: string;
  access_expires_at: string;
  refresh_token: string;
  refresh_expires_at: string;
  subject: { type: 'staff' | 'customer'; uuid: string };
  is_new_customer?: boolean;
}

/** Not in the contract yet: see `vault-api.ts`. */
export interface Balance {
  gold_mg: number;
  silver_mg: number;
}

export interface PassbookEntry {
  uuid: string;
  kind: string;
  metal: Metal;
  quantity_mg: number;
  amount_paise?: number;
  created_at: string;
}

export interface Sip {
  uuid: string;
  metal: Metal;
  amount_paise: number;
  status: 'active' | 'paused' | 'cancelled';
  next_run_at?: string;
}

export interface SipRequest {
  metal: Metal;
  amount_paise: number;
}
