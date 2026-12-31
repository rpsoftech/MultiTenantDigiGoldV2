/** Shapes of the `/v1/admin/fraud` routes in `api/openapi.yaml`. Money is integer paise, metal integer milligrams. */

export type FlagStatus = 'open' | 'dismissed' | 'confirmed';
export type FlagRule = 'velocity' | 'duplicate_account' | 'unusual_withdrawal';
export type Resolution = Exclude<FlagStatus, 'open'>;
export type Hold = 'none' | 'held' | 'released' | 'blocked';

export interface FraudDecision {
  uuid: string;
  decision: 'raised' | Resolution;
  hold: Hold;
  actor_type: 'system' | 'staff';
  note?: string;
  created_at: string;
}

export interface FraudFlag {
  uuid: string;
  rule: FlagRule;
  severity: 'low' | 'medium' | 'high';
  reason_code: string;
  rule_version: number;
  settings_version: number;
  status: FlagStatus;
  hold: Hold;
  /** What the rule looked at: counts, limits and public uuids. */
  inputs: Record<string, string | number>;
  customer_uuid?: string;
  withdrawal_uuid?: string;
  created_at: string;
  resolved_at?: string;
  resolution_note?: string;
  /** Sent for a single flag only, oldest first. */
  decisions?: FraudDecision[];
}

export interface FlagPage {
  items: FraudFlag[];
  next_cursor?: string;
}

export interface FraudSettings {
  velocity: {
    enabled: boolean;
    window_minutes: number;
    max_transactions: number;
    max_daily_buy_paise: number;
    max_daily_withdrawal_requests: number;
    hold_withdrawals: boolean;
  };
  withdrawal: {
    enabled: boolean;
    gold_large_mg: number;
    silver_large_mg: number;
    recent_buy_hours: number;
    recent_buy_percent: number;
    hold: boolean;
  };
  duplicates: { enabled: boolean; lookback_hours: number };
}

export interface FraudSettingsVersion {
  version: number;
  /** True when the shop never saved any. */
  default: boolean;
  settings: FraudSettings;
  note?: string;
  created_at?: string;
}
