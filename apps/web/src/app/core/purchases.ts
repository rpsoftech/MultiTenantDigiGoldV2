/** An online purchase as the purchase lists return it. */
export interface PurchaseRow {
  uuid: string;
  state: string;
  metal: string;
  amount_paise: number;
  quantity_mg: number;
  created_at: string;
  payments: { uuid: string; status: string; amount_paise: number; reason?: string; provider_payment_id?: string }[];
}

export interface PurchasePage {
  items: PurchaseRow[];
  next_cursor?: string;
}
