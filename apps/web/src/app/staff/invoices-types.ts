export interface InvoiceSettings {
  legal_name: string;
  gstin: string;
  state_code: string;
  address: string;
  invoice_prefix: string;
  updated_at?: string;
}

export interface Invoice {
  uuid: string;
  kind: 'invoice' | 'credit_note';
  number: string;
  fiscal_year: string;
  original_number?: string;
  transaction_uuid: string;
  issued_at: string;
  supply_at: string;
  seller: { name: string; gstin?: string; state_code?: string; address?: string };
  buyer: { name: string; address?: string };
  metal: 'gold' | 'silver';
  hsn_code: string;
  quantity_mg: number;
  rate_paise_g: number;
  gross_paise: number;
  discount_paise: number;
  total_paise: number;
  tax: { gst_bps: number; taxable_paise: number; cgst_paise: number; sgst_paise: number; igst_paise: number };
}

export interface InvoicePage {
  items: Invoice[];
  next_cursor?: string;
}

export interface DownloadLink {
  url: string;
  expires_at: string;
}

export interface Finding {
  uuid: string;
  type: string;
  severity: string;
  provider: string;
  provider_payment_id: string;
  purchase_uuid?: string;
  payment_uuid?: string;
  transaction_uuid?: string;
  metal?: string;
  expected_paise?: number;
  actual_paise?: number;
  expected_mg?: number;
  actual_mg?: number;
}

export interface Report {
  uuid: string;
  business_date: string;
  version: number;
  is_current: boolean;
  status: string;
  gateway_check: string;
  vendor_check: string;
  provider?: string;
  failure_code?: string;
  window_start: string;
  window_end: string;
  generated_at: string;
  summary: {
    gateway_payments: number;
    recorded_payments: number;
    ledger_credits: number;
    gateway_captured_paise: number;
    ledger_credited_paise: number;
    ledger_credited_gold_mg: number;
    ledger_credited_silver_mg: number;
    finding_count: number;
    critical_count: number;
  };
  findings?: Finding[];
}
