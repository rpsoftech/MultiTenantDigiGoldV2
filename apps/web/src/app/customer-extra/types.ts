/** Shapes of `api/openapi.yaml` for KYC, invoices and statements. Money is integer paise, metal is integer milligrams. */
import type { Metal } from '../api/types';

export interface KycAttempt {
  uuid: string;
  status: 'pending' | 'verified' | 'rejected' | 'failed';
  pan_masked: string;
  failure_code?: string;
  created_at: string;
}

export interface KycStatus {
  tier: 'none' | 'full';
  pan_masked?: string;
  aadhaar_last4?: string;
  verified_at?: string;
  latest?: KycAttempt;
}

export interface KycTerms {
  version: string;
  body_url: string;
}

export interface CustomerProfile {
  first_name: string;
  last_name: string;
  address: string;
  email: string;
}

export interface Invoice {
  uuid: string;
  kind: 'invoice' | 'credit_note';
  number: string;
  original_number?: string;
  transaction_uuid: string;
  issued_at: string;
  seller: Record<string, string>;
  buyer: Record<string, string>;
  metal: Metal;
  quantity_mg: number;
  rate_paise_g: number;
  total_paise: number;
  tax: { gst_bps: number; taxable_paise: number; cgst_paise: number; sgst_paise: number; igst_paise: number };
}

export interface StatementTotals {
  opening_mg: number;
  credit_mg: number;
  debit_mg: number;
  closing_mg: number;
}

export interface StatementLine {
  line_no: number;
  occurred_at: string;
  transaction_uuid: string;
  type: string;
  metal: Metal;
  quantity_mg: number;
  amount_paise: number;
  balance_mg: number;
}

export interface Statement {
  uuid: string;
  month: string;
  gold: StatementTotals;
  silver: StatementTotals;
  lines?: StatementLine[];
}

export interface DownloadLink {
  url: string;
  expires_at: string;
}
