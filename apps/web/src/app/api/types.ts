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
  /** The shop is reviewing the request: it cannot be taken at the counter until that is over. */
  on_hold?: boolean;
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
  /** Present on purchases only: what an invoice is asked for. */
  transaction_uuid?: string;
}

export type SipFrequency = 'daily' | 'weekly' | 'monthly';

export interface Sip {
  uuid: string;
  metal: Metal;
  amount_paise: number;
  frequency: SipFrequency;
  /** HH:MM, India time. */
  run_time: string;
  /** Weekly plans only, 1 is Monday. */
  day_of_week?: number;
  /** Monthly plans only. */
  day_of_month?: number;
  status: 'active' | 'paused' | 'cancelled';
  next_run_at?: string;
}

export interface SipRequest {
  metal: Metal;
  amount_paise: number;
  frequency: SipFrequency;
  run_time: string;
  /** Weekly only, 1 (Monday) to 5 (Friday). */
  day_of_week?: number;
  /** Monthly only, 1 to 28. */
  day_of_month?: number;
}

/** Give the amount in paise; `displayed_rate_paise_g` is only checked against the server's own rate. */
export interface PurchaseRequest {
  metal: Metal;
  amount_paise: number;
  displayed_rate_paise_g: number;
}

export interface Purchase {
  uuid: string;
  state: 'awaiting_payment' | 'paid' | 'expired' | 'refund_pending' | 'refunded' | 'refund_failed';
  metal: Metal;
  amount_paise: number;
  quantity_mg: number;
  rate_paise_g: number;
  lock_expires_at: string;
  created_at: string;
  provider: string;
  order_id?: string;
  checkout_key?: string;
}

/** What the gateway's checkout hands back. The server checks it and asks the gateway what was really paid. */
export interface PaymentProof {
  payment_id: string;
  signature: string;
}
